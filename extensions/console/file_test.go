package console

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestPublish(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE labels(id INTEGER PRIMARY KEY); CREATE TABLE items(id INTEGER PRIMARY KEY,label_id INTEGER,secondary_id INTEGER REFERENCES labels(id)); INSERT INTO items(id,label_id) VALUES(1,5);INSERT INTO labels VALUES(5)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	open := func() *Workspace {
		w, err := Open(t.Context(), db, sqlite.Dialect{}, Options{Enabled: true, Module: "shop", File: path, Identify: func(context.Context) (string, error) { return "editor", nil }, Base: engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := open()
	const doc = `{resources:[{table:"items",joins:[{name:"label",column:"label_id",table:"labels"}]}]}`
	const relation = `{items(id:1){label{id}}}`
	check := func(w *Workspace) {
		rows := mustQuery(t, w, relation)["items"].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["label"].(map[string]any)["id"] != "5" {
			t.Fatal(rows)
		}
	}
	mustQuery(t, w, `mutation{saveEngineConfigDraft(input:{module:"shop",expectedRevision:"0",document:`+doc+`}){revision}}`)
	mustQuery(t, w, `mutation{publishEngineConfig(input:{module:"shop",expectedRevision:"1",sourceRevision:"1",previewId:"`+previewID(t, w, doc)+`"}){revision}}`)
	check(w)
	check(open())
	// Force a storage error after preview. The live relation must survive.
	const clear = `mutation{saveEngineConfigDraft(input:{module:"shop",expectedRevision:"2",document:{}}){revision}}`
	mustQuery(t, w, clear)
	publish := `mutation{publishEngineConfig(input:{module:"shop",expectedRevision:"3",sourceRevision:"3",previewId:"` + previewID(t, w, "{}") + `"}){revision}}`
	if err = os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, es := query(t, w, publish); len(es) != 1 {
		t.Fatal(es)
	}
	check(w)
	if w.live.Load().revision != "2" {
		t.Fatal("failed persistence changed live revision")
	}
}
