package files

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Source exposes small, individually authorized files. Open must check access
// before opening the key and may return a public URL. The resolver closes the file.
type Source struct {
	Name     string
	MaxBytes int32
	Open     func(context.Context, string) (fs.File, string, error)
	// Index must authorize the caller and return only visible file metadata.
	Index    func(context.Context) (*Index, error)
	MaxLimit int
	cursors  engine.CursorFactory
}

func (my Source) Register(schema *engine.Schema) error {
	if my.MaxBytes <= 0 || my.Open == nil || my.Name == "" {
		return errors.New("invalid file source")
	}
	fields := gql.Fields{
		"key":         {Type: gql.NewNonNull(gql.String)},
		"size":        {Type: gql.NewNonNull(gql.Int), Description: "文件字节数。"},
		"contentType": {Type: gql.NewNonNull(gql.String)},
		"modifiedAt":  {Type: gql.String},
		"url":         {Type: gql.String, Description: "宿主提供的公开地址。"},
		"text":        {Type: gql.String, Description: "UTF-8 文本，编码无效时返回 null。"},
		"data":        {Type: gql.String, Description: "标准 Base64 文件内容。"},
		"etag":        {Type: gql.String, Description: "文件的 SHA-256 十六进制摘要。"},
	}
	args := gql.FieldConfigArgument{"key": {Type: gql.NewNonNull(gql.String)}}
	description := fmt.Sprintf("按相对键读取单个文件，最多 %d 字节。不存在时返回空列表。", my.MaxBytes)
	if my.Index != nil {
		if my.MaxLimit == 0 {
			my.MaxLimit = 200
		}
		if my.MaxLimit < 1 || my.MaxLimit > 200 {
			return errors.New("invalid file page size")
		}
		my.cursors = schema.Cursors(my.Name)
		fields["cursor"] = &gql.Field{Type: gql.String, Description: "仅列表查询返回行游标。"}
		args = my.listArgs()
		description += " 省略 key 时列出可见文件，整页正文共用该字节上限。"
		description += fmt.Sprintf("\n\n`{ %s(prefix: \"\", limit: %d) { key size contentType modifiedAt } }`", my.Name, min(10, my.MaxLimit))
	}
	description += "\n\n`query($key: String!) { " + my.Name + "(key: $key) { key contentType text data } }`"
	obj := gql.NewObject(gql.ObjectConfig{Name: strcase.ToPascal(my.Name), Fields: fields})
	return schema.Query(my.Name, gql.Field{
		Description: description,
		Type:        gql.NewList(gql.NewNonNull(obj)),
		Args:        args,
	}, my.read)
}

type projection struct {
	selected  func(string) bool
	content   bool
	remaining int64
}

func (my Source) read(p gql.ResolveParams, _ engine.Runner) (any, error) {
	selected := engine.Projection(p.Info)
	view := projection{selected, selected("text") || selected("data") || selected("etag"), int64(my.MaxBytes)}
	for _, field := range p.Info.FieldASTs {
		for _, arg := range field.Arguments {
			if (arg.Name.Value == "key" || arg.Name.Value == "prefix") && p.Args[arg.Name.Value] == nil {
				return nil, errors.New("missing file selector")
			}
		}
	}
	key, ok := p.Args["key"].(string)
	if !ok && my.Index != nil {
		return my.page(p, &view)
	}
	if !validKey(key) || len(p.Args) != 1 {
		return nil, errors.New("invalid file key")
	}
	row, err := my.open(p.Context, key, &view)
	if errors.Is(err, fs.ErrNotExist) {
		return []any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return []any{row}, nil
}

func validKey(key string) bool {
	return fs.ValidPath(key) && key != "." && !strings.ContainsAny(key, "\\\x00")
}

func (my Source) open(ctx context.Context, key string, view *projection) (map[string]any, error) {
	f, url, err := my.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	selected, limit := view.selected, view.remaining
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("invalid file")
	}
	row := metadata(Entry{key, info.Size(), info.ModTime()}, selected)
	if url != "" {
		row["url"] = url
	}
	if view.content {
		b, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > limit {
			return nil, errors.New("file too large")
		}
		view.remaining -= int64(len(b))
		row["size"] = len(b)
		if selected("text") && utf8.Valid(b) {
			row["text"] = string(b)
		}
		if selected("data") {
			row["data"] = base64.StdEncoding.EncodeToString(b)
		}
		if selected("etag") {
			row["etag"] = fmt.Sprintf("%x", sha256.Sum256(b))
		}
	}
	return row, nil
}

func metadata(entry Entry, selected func(string) bool) map[string]any {
	row := map[string]any{"key": entry.Key, "size": entry.Size}
	if selected("contentType") {
		kind := mime.TypeByExtension(path.Ext(entry.Key))
		if kind == "" {
			kind = "application/octet-stream"
		}
		row["contentType"] = kind
	}
	if t := entry.ModifiedAt; selected("modifiedAt") && !t.IsZero() {
		row["modifiedAt"] = t.UTC().Format(time.RFC3339Nano)
	}
	return row
}
