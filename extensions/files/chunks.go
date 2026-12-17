package files

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Chunks exposes a version-pinned query over a data URL or external text.
// Name is the public query. Data, Version, MIME and Size are physical columns.
// Read returns standard base64 for exactly count bytes of the stored key.
type Chunks struct {
	Table, Name, Data, Version, MIME, Size string
	Read                                   func(ctx context.Context, key, version string, offset, count int) (string, error)
}

// Full chunks encode to 1 MiB without padding, so clients can hash them successively.
const chunkBytes = 768 << 10

func (my Chunks) Register(schema *engine.Schema) error {
	t := schema.Table(my.Table)
	if t == nil {
		return fmt.Errorf("invalid file table %s", my.Table)
	}
	for _, col := range []string{my.Data, my.Version, my.MIME, my.Size} {
		typ, external := t.Column(col)
		if col == my.Size && typ != "int" || col != my.Size && typ != "text" || external != (col == my.Data && my.Read != nil) {
			return fmt.Errorf("%s: invalid file column %q", my.Name, col)
		}
	}
	lookup, err := t.Lookup([]string{my.Data, my.MIME, my.Size, my.Version}, my.Version, func(d catalog.Dialect) string {
		q := d.Quote
		data, mime := q(my.Data), q(my.MIME)
		if my.Read == nil {
			// The payload is ASCII. Measure its prefix in the same units.
			prefix := mime
			binary, fast := d.(interface{ ASCIIBytes(string) string })
			if fast {
				data, prefix = binary.ASCIIBytes(data), binary.ASCIIBytes(mime)
			}
			// One-based start after "data:" + MIME + ";base64,".
			data = "SUBSTR(" + data + ",14+LENGTH(" + prefix + ")+" + d.Bind(1) + "," + strconv.Itoa(base64.StdEncoding.EncodedLen(chunkBytes)) + ")"
			if fast {
				// Return text so scanning into a Go string needs no byte-slice copy.
				data = "CAST(" + data + " AS TEXT)"
			}
		}
		return data + "," + mime + "," + q(my.Size) + "," + q(my.Version)
	})
	if err != nil {
		return err
	}
	required := gql.NewNonNull
	inputArg := func(t gql.Input, description string) *gql.ArgumentConfig {
		return &gql.ArgumentConfig{Type: t, Description: description}
	}
	return schema.Query(my.Name, gql.Field{Description: "按主键和版本分段读取文件。不可见或版本已变化时返回空。", Type: gql.NewObject(gql.ObjectConfig{Name: strcase.ToPascal(my.Name), Fields: gql.Fields{
		"data":       {Type: required(gql.String), Description: "本段原始字节的标准 Base64。"},
		"size":       {Type: required(gql.Int), Description: "文件总字节数。"},
		"mimeType":   {Type: required(gql.String)},
		"nextOffset": {Type: required(gql.Int), Description: "下一段偏移，等于 size 时读取结束。"},
	}}), Args: gql.FieldConfigArgument{"id": inputArg(required(gql.ID), "记录主键。"), "version": inputArg(required(gql.String), "原件版本。"), "offset": inputArg(required(gql.Int), "首段传 0，后续传 nextOffset。")},
	}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
		offset, version := p.Args["offset"].(int), p.Args["version"].(string)
		if offset < 0 || offset%chunkBytes != 0 || version == "" {
			return nil, errors.New("invalid file range or version")
		}
		var args []any
		if my.Read == nil {
			args = []any{base64.StdEncoding.EncodedLen(offset)}
		}
		rows, err := lookup(p.Context, r, []engine.LookupKey{{ID: p.Args["id"], Value: version}}, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		if !rows.Next() {
			if err = rows.Err(); err != nil {
				return nil, err
			}
			return nil, nil
		}
		var value, kind, storedVersion string
		var size int
		if err = rows.Scan(&value, &kind, &size, &storedVersion); err != nil {
			return nil, err
		}
		if err = rows.Close(); err != nil {
			return nil, err
		}
		// SQL collations can compare different versions as equal.
		if storedVersion != version {
			return nil, nil
		}
		if size <= offset || size > 1<<31-1 {
			return nil, errors.New("invalid file range")
		}
		count := min(chunkBytes, size-offset)
		if my.Read != nil {
			value, err = my.Read(p.Context, value, version, offset, count)
			if err != nil {
				return nil, err
			}
		}
		if len(value) != base64.StdEncoding.EncodedLen(count) {
			return nil, errors.New("invalid file length")
		}
		return map[string]any{"data": value, "size": size, "mimeType": kind, "nextOffset": offset + count}, nil
	})
}
