package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

// scripts/test-s3.sh supplies a disposable gateway. The proxy preserves the
// signed Host header and can reject individual methods without altering data.
func TestObjectLifecycle(t *testing.T) {
	root := os.Getenv("CMS_TEST_BUCKET_DIR")
	if root == "" {
		t.Skip("run scripts/test-s3.sh with a disposable bucket")
	}
	origin, err := url.Parse(os.Getenv("CMS_S3_ENDPOINT"))
	if err != nil || origin.Hostname() != "127.0.0.1" || os.Getenv("CMS_S3_BUCKET") != "media-test" {
		t.Fatal("isolated S3 required")
	}
	proxy := httputil.NewSingleHostReverseProxy(origin)
	var reject atomic.Value
	var gets atomic.Int64
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/gql2sql/") {
			gets.Add(1)
		}
		if r.Method == reject.Load() {
			w.WriteHeader(403)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	t.Setenv("CMS_S3_ENDPOINT", gateway.URL)
	ctx := t.Context()
	d := sqlite.Dialect{}
	path := filepath.Join(t.TempDir(), "cms.db")
	var db *sql.DB
	var store *objects
	var api *engine.Engine
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	open := func() {
		if db != nil {
			check(db.Close())
		}
		db, err = sql.Open("sqlite3", path)
		check(err)
		db.SetMaxOpenConns(1)
		check(seed(db, "sqlite3"))
		store, err = newObjects(d)
		check(err)
		check(store.bind(db, d))
		if (*objects)(nil).bind(db, d) == nil {
			t.Fatal("accepted a storage backend switch")
		}
		api, err = engine.New(ctx, db, d, config(db, d, security{}, store))
		check(err)
	}
	open()
	defer func() { db.Close() }()
	run := func(who, doc string, ok bool) map[string]any {
		t.Helper()
		actor := session{id: who}
		if strings.HasPrefix(who, "gqh.") {
			actor = session{share: digest(who)}
		}
		res := api.Execute(context.WithValue(ctx, identity{}, actor), doc, "", nil)
		if (len(res.Errors) == 0) != ok {
			t.Fatalf("unexpected GraphQL result: %v", res.Errors)
		}
		if !ok {
			return nil
		}
		return res.Data.(map[string]any)
	}
	stage := func(who, text string) string {
		t.Helper()
		hash := digest(text)
		run(who, fmt.Sprintf(`mutation{uploadChunk(sha256:"%s",offset:0,size:%d,data:"%s")}`, hash, len(text), base64.StdEncoding.EncodeToString([]byte(text))), true)
		return hash
	}
	count := func(n int) {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join(root, store.namespace, "*", "*"))
		check(err)
		if len(paths) != n {
			t.Fatalf("found %d objects, want %d", len(paths), n)
		}
	}
	insert := func(id int, hash string) string {
		return fmt.Sprintf(`mutation{assets(insert:{id:%d,name:"sample",fileData:"%s"}){id}}`, id, hash)
	}
	first := insert(101, stage("editor", "old"))
	reject.Store("PUT")
	run("editor", first, false)
	count(0)
	reject.Store("")
	run("editor", first, true)
	run("editor", insert(102, stage("editor", "old")), true)
	count(1)
	run("other", insert(103, stage("other", "old")), true)
	count(2)
	gets.Store(0)
	run("reader", "{assets{id name preview}}", true)
	run("other", "{assets(id:101){fileData}}", true)
	run("other", "{assetArchive(ids:[103,101])}", false)
	if gets.Load() != 0 {
		t.Fatal("metadata or unauthorized access fetched an object")
	}
	read := func(expected string) {
		t.Helper()
		gets.Store(0)
		data := run("reader", "{assets(id:101){fileData copy:fileData}}", true)["assets"].([]any)[0].(map[string]any)
		if data["fileData"] != "data:text/plain;base64,"+base64.StdEncoding.EncodeToString([]byte(expected)) || data["copy"] != data["fileData"] || gets.Load() != 1 {
			t.Fatal("invalid or duplicate read")
		}
	}
	read("old")
	gets.Store(0)
	run("reader", "{assets{fileData}}", true)
	if gets.Load() != 1 {
		t.Fatal("duplicate reads for the same content")
	}
	share := run("publisher", `mutation{saveShare(collection:"assets",item:101,name:"preview",starts:0,ends:0,limit:0)}`, true)["saveShare"]
	token := run("publisher", fmt.Sprintf(`mutation{accessShare(id:"%s")}`, share), true)["accessShare"].(string)
	gets.Store(0)
	part := fmt.Sprintf(`{assetChunk(id:101,version:"%s",offset:0){data nextOffset}}`, digest("data:text/plain;base64,b2xk"))
	for _, data := range []map[string]any{run("other", part, true), run(token, strings.Replace(part, "101", "102", 1), true)} {
		if data["assetChunk"] != nil {
			t.Fatal("read outside file scope")
		}
	}
	if gets.Load() != 0 {
		t.Fatal("denied ranges touched storage")
	}
	if got := run(token, part, true)["assetChunk"].(map[string]any); got["data"] != "b2xk" || got["nextOffset"] != 3 {
		t.Fatal("invalid range")
	}
	run(token, "{assets{fileData}}", true)
	run("publisher", fmt.Sprintf(`mutation{shares(id:"%s",delete:true){id}}`, share), true)
	run(token, "{assets{fileData}}", false)
	run(token, part, false)
	if gets.Load() != 2 {
		t.Fatal("invalid share access count")
	}
	reject.Store("GET")
	run("reader", "{assets(id:101){fileData}}", false)
	reject.Store("")
	gets.Store(0)
	run("reader", "{assetArchive(ids:[101,102])}", true)
	if gets.Load() != 1 {
		t.Fatal("duplicate archive reads")
	}
	replace := fmt.Sprintf(`assets(id:101,update:{fileData:"%s"}){fileData}`, stage("editor", "replacement"))
	// A deferred violation fails at COMMIT, after PUT and the asset update.
	_, err = db.Exec(`CREATE TABLE fault(id INTEGER REFERENCES app_assets(id) DEFERRABLE INITIALLY DEFERRED);
 CREATE TRIGGER fail_commit AFTER UPDATE ON app_assets BEGIN INSERT INTO fault VALUES(-1); END`)
	check(err)
	run("editor", "mutation{"+replace+"}", false)
	_, err = db.Exec("DROP TRIGGER fail_commit")
	check(err)
	count(3)
	open()
	read("old")
	reject.Store("DELETE")
	if store.collect(ctx, db, d) == nil {
		t.Fatal("ignored failed removal")
	}
	count(3)
	reject.Store("")
	open()
	check(store.collect(ctx, db, d))
	count(2)
	run("editor", "mutation{"+replace+"}", true)
	read("replacement")
	check(store.collect(ctx, db, d))
	count(3)
	run("editor", "mutation{assets(id:102,delete:true){id}}", true)
	check(store.collect(ctx, db, d))
	count(2)
	read("replacement")
	run("editor", "mutation{assets(id:101,delete:true){id}}", true)
	check(store.collect(ctx, db, d))
	count(1)
	run("other", "{assets(id:103){fileData}}", true)
	pic, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	check(err)
	run("editor", insert(104, stage("editor", string(pic))), true)
	gets.Store(0)
	run("other", "{assetVariant(id:104,width:5,height:5)}", true)
	run("reader", "{assetVariant(id:104,width:5,height:5)}", true)
	run("reader", "{assetArchive(ids:[104])}", true)
	if gets.Load() != 2 {
		t.Fatal("unexpected variant or archive GET count")
	}
}

// Race a second collector against a published object whose SQL reference
// isn't committed yet. A snapshot taken without the tenant lock can lose it.
func TestObjectSweep(t *testing.T) {
	if os.Getenv("CMS_TEST_BUCKET_DIR") == "" {
		t.Skip("requires disposable S3 gateway")
	}
	db, d := storageDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	store, err := newObjects(d)
	check(err)
	if store == nil || store.bucket != "media-test" {
		t.Fatal("isolated bucket required")
	}
	check(store.bind(db, d))
	ctx := context.WithValue(t.Context(), identity{}, session{tenant: "pending"})
	exec := func(q string) { t.Helper(); _, err := db.Exec(q); check(err) }
	exec("INSERT INTO app_storage(tenant_id) VALUES ('pending')")
	defer exec("DELETE FROM app_storage WHERE tenant_id='pending'")
	defer exec("DELETE FROM app_events WHERE tenant_id='pending'")
	defer exec("DELETE FROM app_assets WHERE tenant_id='pending'")
	tx, err := db.BeginTx(ctx, nil)
	check(err)
	defer tx.Rollback()
	const value = "data:text/plain;base64,YQ=="
	check(store.put(ctx, tx, value))
	done := make(chan error, 1)
	go func() { done <- store.sweep(ctx, db, d, "pending") }()
	select {
	case err := <-done:
		t.Fatalf("collector passed an uncommitted upload: %v", err)
	case <-time.After(250 * time.Millisecond):
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO app_assets(tenant_id,name,file_data,file_version,image_flag,mime_type,file_size,uploaded_by) VALUES ('pending','pending',"+d.Bind(1)+","+d.Bind(2)+",0,'text/plain',1,'editor')", digest(value), digest(value))
	check(err)
	check(tx.Commit())
	check(<-done)
	got, err := store.read(ctx, digest(value))
	check(err)
	if got != value {
		t.Fatal("lost referenced object")
	}
	exec("DELETE FROM app_assets WHERE tenant_id='pending'")
	check(store.sweep(ctx, db, d, "pending"))
	if _, err = store.read(ctx, digest(value)); err == nil {
		t.Fatal("unreferenced object remained")
	}
}

// Competing CMS instances share storage but have independent schemas and caches.
func TestAssetReplace(t *testing.T) {
	db, d := storageDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string) { t.Helper(); _, err := db.Exec(q); check(err) }
	exec("INSERT INTO app_storage(tenant_id) VALUES ('replace')")
	defer exec("DELETE FROM app_storage WHERE tenant_id='replace'")
	exec("INSERT INTO app_roles(tenant_id,name,builtin) VALUES ('replace','editor',1)")
	defer exec("DELETE FROM app_roles WHERE tenant_id='replace'")
	exec("INSERT INTO app_policies(tenant_id,name,access_level) VALUES ('replace','editor','editor')")
	defer exec("DELETE FROM app_policies WHERE tenant_id='replace'")
	exec("INSERT INTO app_role_policies(role_id,policy_id,tenant_id) SELECT r.id,p.id,r.tenant_id FROM app_roles r JOIN app_policies p ON p.tenant_id=r.tenant_id WHERE r.tenant_id='replace'")
	exec("INSERT INTO app_accounts(id,tenant_id,name,role) VALUES ('writer','replace','writer','editor')")
	defer exec("DELETE FROM app_accounts WHERE id='writer'")
	defer exec("DELETE FROM app_uploads WHERE owner_id='writer'")
	defer exec("DELETE FROM app_events WHERE tenant_id='replace'")
	defer exec("DELETE FROM app_assets WHERE tenant_id='replace'")
	ctx := context.WithValue(t.Context(), identity{}, session{id: "writer", tenant: "replace"})
	var apis [2]*engine.Engine
	var store *objects
	for i := range apis {
		var err error
		if os.Getenv("CMS_TEST_BUCKET_DIR") != "" {
			store, err = newObjects(d)
			check(err)
			if store == nil || store.bucket != "media-test" {
				t.Fatal("expected isolated S3")
			}
		}
		check(store.bind(db, d))
		apis[i], err = engine.New(ctx, db, d, config(db, d, security{}, store))
		check(err)
	}
	run := func(doc string) map[string]any {
		t.Helper()
		res := apis[0].Execute(ctx, doc, "", nil)
		if len(res.Errors) > 0 {
			t.Fatal(res.Errors)
		}
		return res.Data.(map[string]any)
	}
	encode := func(value string) string { return base64.StdEncoding.EncodeToString([]byte(value)) }
	stage := func(text string) string {
		run(fmt.Sprintf(`mutation{uploadChunk(sha256:"%s",offset:0,size:%d,data:"%s")}`, digest(text), len(text), encode(text)))
		return digest(text)
	}
	old := run(fmt.Sprintf(`mutation{assets(insert:{name:"sample",fileData:"%s"}){id fileVersion}}`, stage("old")))["assets"].([]any)[0].(map[string]any)
	values := []string{"first", "second"}
	var docs [2]string
	for i, text := range values {
		docs[i] = fmt.Sprintf(`mutation{assets(where:{id:{eq:%v},fileVersion:{eq:"%s"}},update:{fileData:"%s"}){id}}`, old["id"], old["fileVersion"], stage(text))
	}
	var group sync.WaitGroup
	start := make(chan struct{})
	var updated [2]int
	for i, api := range apis {
		group.Go(func() {
			<-start
			res := api.Execute(ctx, docs[i], "", nil)
			if len(res.Errors) > 0 {
				t.Errorf("replace %d: %v", i, res.Errors)
				return
			}
			updated[i] = len(res.Data.(map[string]any)["assets"].([]any))
		})
	}
	close(start)
	group.Wait()
	if updated[0]+updated[1] != 1 {
		t.Fatalf("expected a single winner: %v", updated)
	}
	winner := updated[1]
	loser := 1 - winner
	var key, version string
	var used, events int
	check(db.QueryRow("SELECT file_data,file_version,used_bytes,(SELECT COUNT(*) FROM app_events WHERE tenant_id='replace') FROM app_assets a JOIN app_storage s ON a.tenant_id=s.tenant_id WHERE a.tenant_id='replace'").Scan(&key, &version, &used, &events))
	want := "data:text/plain;base64," + encode(values[winner])
	got, err := store.read(ctx, key)
	check(err)
	if got != want || version != digest(want) || used != len(values[winner]) || events != 2 {
		t.Fatalf("wrong committed result: bytes=%d events=%d", used, events)
	}
	if len(run(docs[loser])["assets"].([]any)) != 0 {
		t.Fatal("stale update succeeded")
	}
	if store != nil {
		if _, err = store.read(ctx, digest("data:text/plain;base64,"+encode(values[loser]))); err == nil {
			t.Fatal("stale update published an object")
		}
	}
	// The loser can deliberately retry against the new version without re-uploading.
	retry := strings.Replace(docs[loser], old["fileVersion"].(string), version, 1)
	if len(run(retry)["assets"].([]any)) != 1 {
		t.Fatal("stale update consumed the upload")
	}
	exec("DELETE FROM app_assets WHERE tenant_id='replace'")
	if store != nil {
		check(store.sweep(ctx, db, d, "replace"))
	}
}
