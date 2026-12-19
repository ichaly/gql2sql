package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
)

func TestRegistryPackages(t *testing.T) {
	db, d := storageDB(t)
	var store *objects
	root := os.Getenv("CMS_TEST_BUCKET_DIR")
	t.Setenv("CMS_EXTENSIONS_LOCATION", "")
	if root != "" {
		var err error
		store, err = newObjects(d)
		if err != nil || store == nil || store.bucket != "media-test" || store.client.EndpointURL().Hostname() != "127.0.0.1" {
			t.Fatal("isolated storage required", err)
		}
		if err := store.bind(db, d); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CMS_EXTENSIONS_LOCATION", "s3")
	}
	const ext = "521a8301-2ddb-47aa-b0d6-8f192ac5b478"
	const version = "0096de7b-803a-48cf-8b4f-1748cbe04a21"
	packet := func(tag string, files ...[2]string) []byte {
		files = append(files, [2]string{"package.json", `{"name":"test-pack","version":"` + tag + `","directus:extension":{"type":"bundle","partial":false,"entries":[{"name":"daily","type":"panel"}]}}`}, [2]string{"dist/index.js", "export default []"})
		return testArchive(t, files...)
	}
	original, wrong := packet("1.0.0"), packet("2.0.0")
	for _, first := range []string{"null", "{}"} {
		if _, err := readManifest(packet("1.0.0", [2]string{"package.json", first})); err == nil {
			t.Fatal("accepted a duplicate manifest")
		}
	}
	for _, name := range []string{"../outside", "dist/index.js", "dir\\bad", "."} {
		if _, err := readManifest(packet("1.0.0", [2]string{name, "ignored"})); err == nil {
			t.Fatal("unexpected package entry", name)
		}
	}
	var dir string
	if store != nil {
		dir = filepath.Join(root, store.prefix("A"), "extensions", digest(original))
	}
	verifyFiles := func(present bool) {
		t.Helper()
		if store == nil {
			return
		}
		for _, name := range []string{"package.json", "dist/index.js"} {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if !present {
				if !os.IsNotExist(err) {
					t.Fatal("package file retained", name, err)
				}
			} else if err != nil || name == "dist/index.js" && string(data) != "export default []" || name == "package.json" && !bytes.Contains(data, []byte(`"name":"test-pack"`)) {
				t.Fatal("package file mismatch", name, err)
			}
		}
	}
	sweep := func(present bool) {
		t.Helper()
		if store == nil {
			return
		}
		if err := store.sweep(t.Context(), db, d, "A"); err != nil {
			t.Fatal(err)
		}
		verifyFiles(present)
	}
	var pause atomic.Bool
	started, resume := make(chan struct{}), make(chan struct{})
	var calls, downloads atomic.Int32
	var payload atomic.Value
	payload.Store(wrong)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if !strings.HasPrefix(r.URL.Path, "/store/") {
			t.Error("missing registry prefix", r.URL.Path)
		}
		switch strings.TrimPrefix(r.URL.Path, "/store") {
		case "/version":
			fmt.Fprint(w, `{"version":"2024-01-29"}`)
		case "/extensions/" + ext:
			fmt.Fprintf(w, `{"data":{"id":%q,"type":"bundle","name":"test-pack","verified":false,"total_downloads":4,"versions":[{"id":%q,"version":"1.0.0","type":"bundle","verified":false,"host_version":"^11","publish_date":"2026-01-01","unpacked_size":300,"file_count":2,"publisher":{"username":"team","verified":true},"bundled":[{"name":"daily","type":"panel"}]}]}}`, ext, version)
		case "/download/" + version:
			if r.URL.RawQuery != "sandbox=true" {
				t.Error("download scope", r.URL)
			}
			downloads.Add(1)
			if pause.Swap(false) {
				close(started)
				select {
				case <-resume:
				case <-r.Context().Done():
					return
				}
			}
			w.Header().Set("Content-Type", "application/gzip")
			w.Write(payload.Load().([]byte))
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("CMS_MARKETPLACE_REGISTRY", srv.URL+"/store/")
	t.Setenv("CMS_MARKETPLACE_TRUST", "")
	t.Setenv("CMS_EXTENSIONS_LIMIT", "")
	build := func(limit int) *engine.Engine {
		t.Helper()
		cfg := config(db, d, security{}, nil)
		if limit >= 0 {
			t.Setenv("CMS_EXTENSIONS_LIMIT", fmt.Sprint(limit))
		}
		market, err := configuredMarketplace(srv.Client().Transport, store)
		if err != nil {
			t.Fatal(err)
		}
		market.installActions(&cfg, d)
		api, err := engine.New(t.Context(), db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	api := build(-1)
	schema, err := api.Introspect(t.Context())
	if err != nil || strings.Contains(string(schema), "extensionPackages") {
		t.Fatal("private package table", err)
	}
	run := func(actor, op, want string) {
		t.Helper()
		ctx := context.WithValue(t.Context(), identity{}, session{id: actor})
		res := api.Execute(ctx, "mutation{"+op+"}", "", nil)
		if want != "" {
			if len(res.Errors) != 1 || res.Errors[0].Message != want || res.Data != nil {
				t.Fatal(op, res)
			}
			return
		}
		data, _ := json.Marshal(res.Data)
		if len(res.Errors) != 0 || string(data) != `{"`+strings.Split(op, "(")[0]+`":true}` {
			t.Fatal(op, res)
		}
	}
	const install = `installRegistryExtension(extension:"` + ext + `",version:"` + version + `")`
	const failed = "operation failed"
	check := func(count int) {
		t.Helper()
		var rows, packages int
		if err := db.QueryRow("SELECT (SELECT count(*) FROM app_extensions WHERE source='registry' AND tenant_id='A'),(SELECT count(*) FROM app_extension_packages WHERE tenant_id='A')").Scan(&rows, &packages); err != nil || rows != count*2 || packages != count {
			t.Fatal(err, rows, packages)
		}
	}
	run("editor", install, "access denied")
	run("admin", `uninstallRegistryExtension(id:"1ed33490-e710-477b-9125-e2e0cdc6d881")`, failed)
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	run("admin", strings.Replace(install, version, ext, 1), failed)
	if downloads.Load() != 0 {
		t.Fatal(downloads.Load())
	}
	run("admin", install, failed)
	check(0)
	payload.Store(original)
	var roots int
	if err := db.QueryRow("SELECT count(*) FROM app_extensions WHERE tenant_id='A' AND kind IS NOT NULL AND bundle IS NULL").Scan(&roots); err != nil || roots < 2 {
		t.Fatal(roots, err)
	}
	api = build(roots + 1)
	for _, actor := range []string{"admin", "editor"} {
		ctx := context.WithValue(t.Context(), identity{}, session{id: actor})
		res := api.Execute(ctx, "{registryExtensionLimit}", "", nil)
		raw, _ := json.Marshal(res.Data)
		if actor == "editor" {
			if len(res.Errors) != 1 || res.Data != nil {
				t.Fatal(res)
			}
		} else if len(res.Errors) != 0 || string(raw) != fmt.Sprintf(`{"registryExtensionLimit":%d}`, roots+1) {
			t.Fatal(res)
		}
	}
	run("admin", install, failed)
	check(0)
	verifyFiles(false)
	api = build(roots + 2)
	if store != nil {
		bucket := store.bucket
		store.bucket = "missing-market-test"
		run("admin", install, failed)
		store.bucket = bucket
		check(0)
		verifyFiles(false)
	}
	run("admin", install+` uninstallRegistryExtension(id:"unknown")`, failed)
	check(0)
	verifyFiles(true)
	sweep(false)
	run("admin", install, "")
	sweep(true)
	check(1)
	run("admin", install, failed)
	check(1)
	var parent, child string
	var state int
	if err := db.QueryRow("SELECT p.id,c.id,p.partial_flag FROM app_extensions p JOIN app_extensions c ON c.bundle=p.id WHERE p.name='test-pack' AND c.name='daily' AND p.tenant_id='A' AND p.release_tag='1.0.0' AND c.enabled=1").Scan(&parent, &child, &state); err != nil || state != 0 {
		t.Fatal(err, state)
	}
	uninstall := `uninstallRegistryExtension(id:"` + parent + `")`
	reinstall := `reinstallRegistryExtension(id:"` + parent + `")`
	run("admin", strings.Replace(uninstall, parent, child, 1), failed)
	run("admin", strings.Replace(reinstall, parent, child, 1), failed)
	run("admin", `updateExtension(id:"`+parent+`",enabled:false)`, "")
	run("admin", reinstall, failed)
	check(1)
	api = build(roots + 3)
	payload.Store(original[:len(original)-5])
	run("admin", reinstall, failed)
	payload.Store(original)
	if _, err := db.Exec("UPDATE app_extension_packages SET payload="+d.Bind(1)+" WHERE extension_id="+d.Bind(2), []byte{0}, ext); err != nil {
		t.Fatal(err)
	}
	if store != nil {
		if err := os.Remove(filepath.Join(dir, "dist/index.js")); err != nil {
			t.Fatal(err)
		}
	}
	run("admin", reinstall, "")
	verifyFiles(true)
	var stored []byte
	var hash string
	if err := db.QueryRow("SELECT p.payload,p.archive_hash,e.enabled FROM app_extension_packages p JOIN app_extensions e ON e.id=p.installation WHERE p.extension_id="+d.Bind(1)+" AND p.version_id="+d.Bind(2), ext, version).Scan(&stored, &hash, &state); err != nil || !bytes.Equal(stored, original) || hash != digest(original) || state != 0 {
		t.Fatal(err, hash, state)
	}
	run("admin", uninstall+` deleteExtension(id:"unknown")`, failed)
	check(1)
	sweep(true)
	if rowLock(d) == "" {
		run("admin", uninstall, "")
	} else {
		// A second connection must be able to uninstall while the download waits.
		pause.Store(true)
		done := make(chan bool, 1)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		admin := context.WithValue(ctx, identity{}, session{id: "admin"})
		go func() {
			result := api.Execute(admin, "mutation{"+reinstall+"}", "", nil)
			done <- result.Data == nil && len(result.Errors) == 1 && result.Errors[0].Message == failed
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("download did not start")
		}
		result := api.Execute(admin, "mutation{"+uninstall+"}", "", nil)
		close(resume)
		data, _ := json.Marshal(result.Data)
		if !<-done || ctx.Err() != nil || len(result.Errors) != 0 || string(data) != `{"uninstallRegistryExtension":true}` {
			t.Fatal("concurrent uninstall", result, ctx.Err())
		}
	}

	check(0)
	sweep(false)
}

func testArchive(t *testing.T, files ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzipWriter := gzip.NewWriter(&buf)
	wr := tar.NewWriter(gzipWriter)

	for _, file := range files {
		if err := wr.WriteHeader(&tar.Header{Name: "package/" + file[0], Size: int64(len(file[1])), Mode: 0644}); err != nil {
			t.Fatal(err)
		}
		if _, err := wr.Write([]byte(file[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := wr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
