package main

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/base64"
	"io"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// The numeric prefix disambiguates duplicate and case-insensitive names.
// A user-supplied value always occupies exactly one ZIP path segment.
func archiveName(id int64, name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	runes := []rune(strings.Trim(name, " ."))
	return strconv.FormatInt(id, 10) + "-" + string(runes[:min(54, len(runes))])
}

const maxEntries = 200

func (my *objects) assetArchive(d catalog.Dialect) engine.Action {
	b := d.Bind

	const fields = "a.id,COALESCE(NULLIF(a.filename_download,''),a.name),a.mime_type,a.file_data,a.file_size"
	folders := `WITH RECURSIVE tree(id,parent_id,name) AS (
 SELECT id,parent_id,name FROM app_folders WHERE tenant_id=` + b(1) + " AND id=" + b(2) + `
 UNION SELECT f.id,f.parent_id,f.name FROM app_folders f JOIN tree t ON f.parent_id=t.id WHERE f.tenant_id=` + b(3) + `
 ) SELECT t.id,COALESCE(t.parent_id,0),t.name,` + fields + " FROM tree t LEFT JOIN app_assets a ON a.folder_id=t.id AND a.tenant_id=" + b(4)

	return engine.Action{Resource: "AppAsset", Type: gql.NewNonNull(gql.String), Description: "选择一组文件或一个文件夹，返回包含原文件的 ZIP data URL。最多 200 项、10 MiB。", Args: gql.FieldConfigArgument{
		"ids": {Type: gql.NewList(gql.NewNonNull(gql.ID))}, "folder": {Type: gql.ID},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
		ids, _ := a["ids"].([]any)
		folder := a["folder"]
		if (folder != nil) == (a["ids"] != nil) || len(ids) > maxEntries || folder == nil && len(ids) == 0 {
			return nil, unavailable
		}

		query, args := folders, []any{g.Tenant, folder, g.Tenant, g.Tenant}
		var root int64
		var err error
		if folder != nil {
			root, err = strconv.ParseInt(folder.(string), 10, 64)
			if err != nil {
				return nil, unavailable
			}
		} else {
			params := make([]string, len(ids))
			for i := range ids {
				params[i] = b(i + 2)
			}
			query = "SELECT 0,0,''," + fields + " FROM app_assets a WHERE a.tenant_id=" + b(1) + " AND a.id IN (" + strings.Join(params, ",") + ")"
			args = append([]any{g.Tenant}, ids...)
		}
		rows, err := r.QueryContext(ctx, query+" LIMIT "+strconv.Itoa(maxEntries+1), args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return my.zipAssets(ctx, rows, root, len(ids))
	}}
}

func (my *objects) zipAssets(ctx context.Context, rows *sql.Rows, root int64, selected int) (string, error) {
	var err error
	type directory struct {
		parent int64
		name   string
	}
	type file struct {
		parent     int64
		name, data string
		size       int
	}
	dirs := map[int64]directory{}
	var files []file
	var keys []string
	total := 0
	for rows.Next() {
		var dir, parent int64
		var id *int64
		var size sql.NullInt64
		var label string
		var name, mime, url *string
		if err = rows.Scan(&dir, &parent, &label, &id, &name, &mime, &url, &size); err != nil {
			return "", err
		}
		if selected == 0 && dirs[dir].name == "" {
			dirs[dir] = directory{parent, archiveName(dir, label)}
		}
		if id != nil {
			if url == nil || name == nil || mime == nil {
				return "", unavailable
			}
			if !size.Valid || size.Int64 < 1 || size.Int64 > maxFile {
				return "", unavailable
			}
			total += int(size.Int64)
			if total > 10<<20 {
				return "", unavailable
			}
			if my != nil {
				keys = append(keys, *url)
			}
			ext := fileExtensions[*mime]
			if ext == "" {
				return "", unavailable
			}

			base := strings.TrimSuffix(*name, path.Ext(*name))
			files = append(files, file{dir, archiveName(*id, base) + "." + ext, *url, int(size.Int64)})
		}
		if len(dirs)+len(files) > maxEntries {
			return "", unavailable
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if selected != 0 && len(files) != selected || selected == 0 && len(dirs) == 0 {
		return "", unavailable
	}
	var originals map[string]any
	if len(keys) > 0 {
		slices.Sort(keys)
		originals, err = my.load(ctx, nil, slices.Compact(keys))
		if err != nil {
			return "", err
		}
	}
	for i := range files {
		url := files[i].data
		if my != nil {
			url, _ = originals[url].(string)
		}
		_, data, ok := strings.Cut(url, ",")
		if !ok || base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(data, "="))) != files[i].size {
			return "", unavailable
		}
		files[i].data = data
	}
	var output strings.Builder
	output.Grow(base64.StdEncoding.EncodedLen(total) + 256*(len(files)+len(dirs)))
	output.WriteString("data:application/zip;base64,")
	encoded := base64.NewEncoder(base64.StdEncoding, &output)
	archive := zip.NewWriter(encoded)
	paths := map[int64]string{}
	for _, id := range slices.Sorted(maps.Keys(dirs)) {
		var pending []int64
		current := id
		for paths[current] == "" {
			dir, ok := dirs[current]
			if !ok || len(pending) >= len(dirs) {
				return "", unavailable
			}
			pending = append(pending, current)
			if current == root {
				break
			}
			current = dir.parent
		}
		prefix := paths[current]
		for _, key := range slices.Backward(pending) {
			prefix += dirs[key].name + "/"
			if len(prefix) > 3800 {
				return "", unavailable
			}
			paths[key] = prefix
		}
		if _, err = archive.Create(paths[id]); err != nil {
			return "", err
		}
	}
	buf := make([]byte, 32<<10)
	for _, f := range files {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		w, err := archive.CreateHeader(&zip.FileHeader{Name: paths[f.parent] + f.name, Method: zip.Store})
		if err != nil {
			return "", err
		}
		if _, err = io.CopyBuffer(w, base64.NewDecoder(base64.StdEncoding, strings.NewReader(f.data)), buf); err != nil {
			return "", err
		}
	}
	if err = archive.Close(); err != nil {
		return "", err
	}
	if err = encoded.Close(); err != nil {
		return "", err
	}
	return output.String(), nil
}
