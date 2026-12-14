package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"image"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

// Time just the transactional assembly, integrity check and cleanup. Reuse the
// same realistic PNG and staged rows, excluding network and thumbnail encoding.
func BenchmarkUploadResolve(b *testing.B) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA foreign_keys=ON;" + uploadDDL); err != nil {
		b.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 384, 384))
	rng := rand.NewPCG(1, 2)
	for i := 0; i < len(img.Pix); i += 4 {
		n := rng.Uint64()
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(n), byte(n>>8), byte(n>>16), 255
	}
	var buf bytes.Buffer
	if err = png.Encode(&buf, img); err != nil {
		b.Fatal(err)
	}
	data := buf.Bytes()
	ctx := context.WithValue(b.Context(), identity{}, session{id: "editor", tenant: "A", edit: true})
	hash := digest(string(data))
	key, err := uploadKey(ctx, hash)
	if err != nil || len(data) > maxFile {
		b.Fatal(err, len(data))
	}
	if _, err = db.Exec("INSERT INTO app_uploads VALUES (?,'editor',?,?,4102444800)", key, len(data), len(data)); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < len(data); i += partSize {
		part := data[i:min(i+partSize, len(data))]
		if _, err = db.Exec("INSERT INTO app_parts VALUES (?,?,?)", key, i, part); err != nil {
			b.Fatal(err)
		}
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	input := (*objects)(nil).uploadInput(sqlite.Dialect{})
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			b.Fatal(err)
		}
		url, err := input.Resolve(ctx, tx, hash)
		if err != nil || url != want {
			tx.Rollback()
			b.Fatal("bad assembly", err)
		}
		if err = tx.Rollback(); err != nil {
			b.Fatal(err)
		}
	}
}

func storageDB(t testing.TB) (*sql.DB, catalog.Dialect) {
	t.Helper()
	driver, dsn := os.Getenv("CMS_QUOTA_TEST_DRIVER"), os.Getenv("CMS_QUOTA_TEST_DSN")
	if driver == "" {
		driver, dsn = "sqlite3", sqliteDSN(filepath.Join(t.TempDir(), "quota.db"))
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var d catalog.Dialect = sqlite.Dialect{}
	if driver == "sqlite3" {
		if err := seed(db, driver); err != nil {
			t.Fatal(err)
		}
	} else {
		d = mysql.Dialect{}
		query := "SELECT DATABASE()"
		if driver == "pgx" {
			d = postgres.Dialect{}
			query = "SELECT current_database()"
		}
		var name string
		if err := db.QueryRow(query).Scan(&name); err != nil || name != "cms_e2e" {
			t.Fatal("expected isolated cms_e2e")
		}
	}
	return db, d
}

// Use two physical connections. The browser tests exercise the public API but
// the demo HTTP host deliberately serializes access through one connection.
func TestStorageQuota(t *testing.T) {
	db, _ := storageDB(t)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO app_storage(tenant_id,limit_bytes) VALUES ('race',3)")
	defer exec("DELETE FROM app_storage WHERE tenant_id='race'")
	defer exec("DELETE FROM app_events WHERE tenant_id='race'")
	defer exec("DELETE FROM app_assets WHERE tenant_id='race'")
	compete := func(first, second string) {
		t.Helper()
		ctx := t.Context()
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, query := range []string{first, second} {
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			go func() {
				<-start
				_, err := conn.ExecContext(ctx, query)
				results <- err
			}()
		}
		close(start)
		a, b := <-results, <-results
		if (a == nil) == (b == nil) {
			t.Fatalf("expected one accepted write: %v, %v", a, b)
		}
	}
	const data = "data:text/plain;base64,YQ=="
	insert := "INSERT INTO app_assets(tenant_id,file_data,file_version,image_flag,mime_type,file_size,uploaded_by,name,upload_id) VALUES ('race','" + data + "','" + digest(data) + "',0,'text/plain',1,'editor',"
	one := insert + "'one','request-1')"
	// Replaying a creation must consume only one byte and produce one event.
	// A distinct request for identical bytes is a separate asset.
	compete(one, one)
	exec(insert + "'two','request-2')")
	const replace = "UPDATE app_assets SET file_size=2,file_data='data:text/plain;base64,YWI=' WHERE tenant_id='race' AND name="
	compete(replace+"'one'", replace+"'two'")
	var used, total, events int
	if err := db.QueryRow("SELECT used_bytes,(SELECT SUM(file_size) FROM app_assets WHERE tenant_id='race'),(SELECT COUNT(*) FROM app_events WHERE tenant_id='race') FROM app_storage WHERE tenant_id='race'").Scan(&used, &total, &events); err != nil || used != 3 || total != 3 || events != 3 {
		t.Fatalf("used=%d total=%d events=%d err=%v", used, total, events, err)
	}
}

func BenchmarkUploadStatus(b *testing.B) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(uploadDDL); err != nil {
		b.Fatal(err)
	}
	cfg := engine.Config{Queries: map[string]engine.Action{}, Actions: map[string]engine.Action{}}
	registerUploads(&cfg, sqlite.Dialect{})
	ctx := context.WithValue(b.Context(), identity{}, session{id: "editor", tenant: "A", edit: true})
	hash := digest("status")
	key, err := uploadKey(ctx, hash)
	if err != nil {
		b.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO app_uploads VALUES (?,'editor',?,?,4102444800)", key, maxFile, partSize); err != nil {
		b.Fatal(err)
	}
	status := cfg.Queries["uploadStatus"]
	args := map[string]any{"sha256": hash}
	b.ReportAllocs()
	for b.Loop() {
		result, err := status.Run(ctx, db, engine.Grant{Tenant: "A"}, args)
		if err != nil || result.(map[string]any)["offset"] != partSize {
			b.Fatal(err)
		}
	}
}

// Measure slot admission independently of base64 decoding and payload transfer.
// Roll back so every iteration starts with the same number of free slots.
func BenchmarkUploadAdmission(b *testing.B) {
	db, d := storageDB(b)
	ctx := context.WithValue(b.Context(), identity{}, session{id: "editor", tenant: "A", edit: true})
	key, err := uploadKey(ctx, digest("admission"))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			b.Fatal(err)
		}
		err = beginUpload(ctx, tx, d, key, maxFile, partSize, false)
		if end := tx.Rollback(); err != nil || end != nil {
			b.Fatal(err, end)
		}
	}
}
