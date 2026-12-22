package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/dbhooks"
	gqlhooks "gitee.com/ichaly/gql2sql/extensions/dbhooks/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/trigger"
)

type observedCache struct {
	entries sync.Map
	hits    atomic.Int64
}

func (my *observedCache) Get(_ context.Context, key string) (string, error) {
	value, ok := my.entries.Load(key)
	if !ok {
		return "", nil
	}
	my.hits.Add(1)
	return value.(string), nil
}
func (my *observedCache) Set(_ context.Context, key, value string, _ time.Duration) error {
	my.entries.Store(key, value)
	return nil
}

// A separate writer process shares only the SQLite file with the caching reader.
func TestHookClock(t *testing.T) {
	ctx := t.Context()
	file, writer := os.LookupEnv("GQL2SQL_TEST_HOOK_CHILD")
	if !writer {
		file = filepath.Join(t.TempDir(), "clock.sqlite")
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if !writer {
		if _, err = db.Exec("CREATE TABLE notes(id INTEGER PRIMARY KEY, title TEXT);INSERT INTO notes VALUES(1,'old')"); err != nil {
			t.Fatal(err)
		}
	}
	d := sqlite.Dialect{}
	resource := engine.Resource{Table: "notes", Fields: []string{"id", "title"}, Writable: []string{"title"}, Operations: []string{"get", "list", "update"}}
	clock, err := trigger.Manual(ctx, db, d, resource)
	if err != nil {
		t.Fatal(err)
	}
	if !writer {
		if err := clock.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	notes, err := dbhooks.New("notes", dbhooks.Invalidate(clock))
	if err != nil {
		t.Fatal(err)
	}
	cache := new(observedCache)
	api, err := engine.New(ctx, db, d, engine.Config{Resources: []engine.Resource{resource}, Cache: cache, CacheNamespace: "notes",
		Policy:   func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		Revision: clock.Revision, Writes: gqlhooks.New(notes)})
	if err != nil {
		t.Fatal(err)
	}
	check := func(doc, want string) {
		t.Helper()
		res := api.Execute(ctx, doc, "", nil)
		got, err := json.Marshal(res.Data)
		if err != nil || len(res.Errors) > 0 || string(got) != want {
			t.Fatal(string(got), err, res.Errors)
		}
	}
	if writer {
		check(`mutation{a:notes(id:1,update:{title:"one"}){title} b:notes(id:1,update:{title:"new"}){title}}`, `{"a":[{"title":"one"}],"b":[{"title":"new"}]}`)
		return
	}
	const read = `{notes{title}}`
	for range 2 {
		check(read, `{"notes":[{"title":"old"}]}`)
	}
	if cache.hits.Load() != 1 {
		t.Fatal("no initial cache hit")
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHookClock$")
	cmd.Env = append(os.Environ(), "GQL2SQL_TEST_HOOK_CHILD="+file)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("writer: %v %s", err, out)
	}
	for range 2 {
		check(read, `{"notes":[{"title":"new"}]}`)
	}
	var version int
	if err := db.QueryRow("SELECT version FROM __gql2sql_revisions").Scan(&version); err != nil || version != 1 || cache.hits.Load() != 2 {
		t.Fatal(version, err, cache.hits.Load())
	}
	if _, err := db.Exec("DELETE FROM __gql2sql_revisions"); err != nil {
		t.Fatal(err)
	}
	res := api.Execute(ctx, `mutation{notes(id:1,update:{title:"lost"}){title}}`, "", nil)
	if len(res.Errors) == 0 || res.Data != nil {
		t.Fatal("committed without clock")
	}
	check(read, `{"notes":[{"title":"new"}]}`)
	if cache.hits.Load() != 2 {
		t.Fatal("cached without clock")
	}
}
