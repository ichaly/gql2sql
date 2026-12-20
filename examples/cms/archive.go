package main

import (
	"archive/zip"
	"cmp"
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
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

// Files and subdirectories share a namespace in the extracted directory.
type archiveEntry struct {
	parent int64
	name   string
}

type archiveNames map[archiveEntry]int

func (my archiveNames) add(entry archiveEntry) string {
	base := archiveEntry{entry.parent, strings.ToLower(entry.name)}
	n := my[base]
	if n == 0 {
		my[base] = 1
		return entry.name
	}
	for {
		suffix := " (" + strconv.Itoa(n) + ")"
		n++
		candidate := archiveEntry{entry.parent, base.name + suffix}
		if my[candidate] == 0 {
			my[base] = n
			my[candidate] = 1
			return entry.name + suffix
		}
	}
}

// Leave room for the MIME extension and the largest duplicate suffix.
func archiveName(id int64, name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return -1
		}
		return r
	}, norm.NFC.String(name))
	name = strings.Trim(name, " .")
	if len(name) > 240 {
		end := 240
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = strings.TrimRight(name[:end], " .")
	}
	stem, _, _ := strings.Cut(name, ".")
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "", "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return strconv.FormatInt(id, 10)
	case "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return strconv.FormatInt(id, 10)
	}
	return name
}

const maxEntries = 200

func (my *objects) assetArchive(d catalog.Dialect) engine.Action {
	b := d.Bind

	const fields = "a.id,COALESCE(NULLIF(a.filename_download,''),a.name),a.mime_type,a.file_data,a.file_size"
	folders := folderTree(d, 1) + ` SELECT t.id,COALESCE(t.parent_id,0),t.name,` + fields + " FROM tree t LEFT JOIN app_assets a ON a.folder_id=t.id AND a.tenant_id=" + b(4)

	return engine.Action{Resource: "AppAssets", Type: gql.NewNonNull(gql.String), Description: "选择一组文件或一个文件夹，返回包含原文件的 ZIP data URL。最多 200 项、10 MiB。", Args: gql.FieldConfigArgument{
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
	type file struct {
		archiveEntry
		id   int64
		data string
		size int
	}
	dirs := map[int64]archiveEntry{}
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
			dirs[dir] = archiveEntry{parent, archiveName(dir, label)}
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
			files = append(files, file{archiveEntry{dir, archiveName(*id, base) + "." + ext}, *id, *url, int(size.Int64)})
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
	slices.SortFunc(files, func(a, b file) int { return cmp.Compare(a.id, b.id) })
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
	names := make(archiveNames, len(files)+len(dirs))
	order := slices.Sorted(maps.Keys(dirs))
	// Assign suffixes by key even if a descendant sorts before its parent.
	for _, id := range order {
		dir := dirs[id]
		dir.name = names.add(dir)
		dirs[id] = dir
	}
	for _, id := range order {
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
		w, err := archive.CreateHeader(&zip.FileHeader{Name: paths[f.parent] + names.add(f.archiveEntry), Method: zip.Store})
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
