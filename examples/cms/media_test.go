package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"image"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestFocusCrop(t *testing.T) {
	src := image.Rect(10, 20, 130, 100)
	for _, tc := range []struct {
		w, h, x, y int
		want       image.Rectangle
	}{
		{120, 80, 0, 0, src},
		{40, 80, 0, 0, image.Rect(10, 20, 50, 100)},
		{40, 80, 5000, 5000, image.Rect(50, 20, 90, 100)},
		{40, 80, 10000, 10000, image.Rect(90, 20, 130, 100)},
		{240, 80, 5000, 1250, image.Rect(10, 20, 130, 60)},
		{240, 80, 5000, 6250, image.Rect(10, 50, 130, 90)},
		{240, 80, 10000, 10000, image.Rect(10, 60, 130, 100)},
		{1024, 1, 0, 10000, image.Rect(10, 99, 130, 100)},
	} {
		if got := focusCrop(src, tc.w, tc.h, tc.x, tc.y); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestMediaScope(t *testing.T) {
	grant := engine.Grant{Tenant: "A", Match: map[string]any{"tenant_id": "A"}}
	for _, tc := range []struct {
		query, resource, column string
		args                    map[string]any
	}{
		{"assetVariant", "AppAssets", "file_data", map[string]any{"id": "1", "width": 1, "height": 1}},
		{"assetVariant", "AppAssetPresets", "quality", map[string]any{"id": "1", "preset": "2"}},
		{"assetArchive", "AppAssets", "filename_download", map[string]any{"ids": []any{"1"}}},
		{"assetArchive", "AppFolders", "parent_id", map[string]any{"folder": "1"}},
	} {
		for _, deny := range []bool{true, false} {
			checked := false
			cfg := engine.Config{Queries: map[string]engine.Action{}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				g := engine.Grant{Tenant: "A"}
				if a.Resource == tc.resource && a.Action == "list" && slices.Contains(a.Reads, tc.column) {
					checked = true
					if deny {
						return g, unavailable
					}
					g.Match = map[string]any{"id": 2}
				}
				return g, nil
			}}
			(*objects)(nil).registerMedia(&cfg, sqlite.Dialect{})
			if _, err := cfg.Queries[tc.query].Run(t.Context(), nil, grant, tc.args); err == nil || !checked {
				t.Fatalf("%s did not enforce %s.%s", tc.query, tc.resource, tc.column)
			}
		}
	}
}

func TestArchiveLimits(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Each row reuses a single bound value. Verify both limits before encoding the ZIP.
	for _, tc := range []struct {
		n, size int
		ok      bool
	}{{200, 1, true}, {201, 1, false}, {21, 500000, false}} {
		data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, tc.size))
		rows, err := db.Query(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<?)
 SELECT 0,0,'',i,'a.png','image/png',?,? FROM ids`, tc.n, data, tc.size)
		if err != nil {
			t.Fatal(err)
		}
		result, err := (*objects)(nil).zipAssets(t.Context(), rows, 0, tc.n)
		rows.Close()
		if (err == nil) != tc.ok || (result != "") != tc.ok {
			t.Fatalf("n=%d size=%d: %v", tc.n, tc.size, err)
		}
	}
}

// Time the folder query and ZIP encoding. The fixture is already encoded,
// as it would be after upload. ZIP Store copies bytes without recompression.
func BenchmarkAssetArchive(b *testing.B) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	const size = 65536
	const count = 16
	data := "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, size))
	if _, err = db.Exec(`CREATE TABLE app_folders(id INTEGER PRIMARY KEY,tenant_id TEXT,parent_id INTEGER,name TEXT);
 INSERT INTO app_folders VALUES(1,'A',NULL,'root'),(2,'A',1,'sub');
 CREATE TABLE app_assets(id INTEGER PRIMARY KEY,tenant_id TEXT,folder_id INTEGER,name TEXT,filename_download TEXT,mime_type TEXT,file_data TEXT,file_size INTEGER);
 WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<?)
 INSERT INTO app_assets SELECT i,'A',1+(i%2),'file',NULL,'image/png',?,? FROM ids`, count, data, size); err != nil {
		b.Fatal(err)
	}
	query := (*objects)(nil).assetArchive(sqlite.Dialect{})
	args := map[string]any{"folder": "1"}
	grant := engine.Grant{Tenant: "A"}
	b.SetBytes(size * count)
	for b.Loop() {
		result, err := query.Run(b.Context(), db, grant, args)
		if err != nil || len(result.(string)) < base64.StdEncoding.EncodedLen(count*size) {
			b.Fatal("incomplete archive", err)
		}
	}
}

func TestVariantFit(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 80, 40))
	for i := 3; i < len(src.Pix); i += 4 {
		src.Pix[i] = 255
	}
	for _, tc := range []struct {
		fit  string
		size int
		want image.Point
		edge uint32
	}{
		{"cover", 32, image.Pt(32, 32), 65535},
		{"contain", 32, image.Pt(32, 32), 0},
		{"inside", 32, image.Pt(32, 16), 65535},
		{"inside", 128, image.Pt(80, 40), 65535},
		{"fill", 32, image.Pt(32, 32), 65535},
	} {
		v := variant{width: tc.size, height: tc.size, fit: tc.fit, format: "png"}
		encoded, err := v.render(src, 5000, 5000)
		if err != nil {
			t.Fatal(err)
		}
		got, _, _, err := decodeImage(encoded)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, edge := got.At(0, 0).RGBA()
		_, _, _, center := got.At(tc.want.X/2, tc.want.Y/2).RGBA()
		if got.Bounds().Size() != tc.want || edge != tc.edge || center != 65535 {
			t.Errorf("%+v: %v edge %d center %d", tc, got.Bounds(), edge, center)
		}
	}
}
