package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	gql "github.com/gql-go/graphql"
)

type fileBinder func(session, string, string) (func(context.Context) (string, error), error)

func (my *generation) registerFile(s *engine.Schema, cfg *engine.Config, db *sql.DB) (fileBinder, error) {
	if my.endpoint != ai.OpenAIChat || strings.TrimSpace(my.key) == "" {
		return nil, nil
	}
	t := s.Table("app_assets")
	if t == nil {
		return nil, unavailable
	}
	// Recheck the original read grant and version without fetching the bytes again.
	lookup, err := t.Lookup([]string{"file_data", "file_version", "mime_type"}, "file_version", func(d catalog.Dialect) string { return d.Quote("file_version") })
	if err != nil {
		return nil, err
	}
	factory := s.Cursors("aiFileUpload")
	cursor := func(owner string) (*engine.Cursor, error) { return factory([]string{owner, my.endpoint, my.model}) }
	authenticate := cfg.Authenticate
	bind := func(actor session, owner, token string) (func(context.Context) (string, error), error) {
		c, err := cursor(owner)
		if err != nil {
			return nil, err
		}
		v, err := c.Decode(token, 3)
		if err != nil {
			return nil, unavailable
		}
		return func(ctx context.Context) (string, error) {
			fresh, err := authenticate(context.WithValue(actor.context(ctx), toolOwner{}, owner), db)
			if err != nil || fresh == nil {
				return "", unavailable
			}
			rows, err := lookup(fresh, db, v[0], v[1])
			if err != nil {
				return "", err
			}
			defer rows.Close()
			var version string
			if !rows.Next() || rows.Scan(&version) != nil || version != v[1] || rows.Next() || rows.Err() != nil {
				return "", unavailable
			}
			return v[2].(string), nil
		}, nil
	}
	args := gql.FieldConfigArgument{"asset": {Type: gql.NewNonNull(gql.ID)}, "version": {Type: gql.NewNonNull(gql.String)}}
	fields := gql.Fields{"id": {Type: gql.NewNonNull(gql.ID)}, "size": {Type: gql.NewNonNull(gql.Int)}}
	return bind, s.ExternalMutation("aiFileUpload", "将当前有权读取的指定版本 PDF 发送给 OpenAI，返回本人可用的附件引用。", args, fields, func(p gql.ResolveParams) (any, error) {
		owner, err := aiOwner(p.Context)
		if err != nil || my.api == nil {
			return nil, unavailable
		}
		c, err := cursor(owner)
		if err != nil {
			return nil, err
		}
		who := p.Context.Value(identity{}).(session)
		ctx := context.WithValue(session{id: who.id, hash: who.hash}.context(p.Context), toolOwner{}, owner)
		const doc = `query Attach($asset:ID!,$version:String!){assets(where:{id:{eq:$asset},fileVersion:{eq:$version},mimeType:{eq:"application/pdf"}}){fileData fileVersion mimeType}}`
		res := my.api.Execute(ctx, doc, "", p.Args)
		if len(res.Errors) != 0 {
			return nil, unavailable
		}
		assets, _ := res.Data.(map[string]any)["assets"].([]any)
		if len(assets) != 1 {
			return nil, unavailable
		}
		row := assets[0].(map[string]any)
		const pdf = "application/pdf"
		value, _ := row["fileData"].(string)
		encoded, ok := strings.CutPrefix(value, "data:"+pdf+";base64,")
		if !ok || row["mimeType"] != pdf || row["fileVersion"] != p.Args["version"] || len(encoded) > base64.StdEncoding.EncodedLen(maxFile) {
			return nil, unavailable
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(data) > maxFile || fileType(data) != pdf {
			return nil, unavailable
		}
		files := ai.Files{Provider: "openai", Key: my.key, Transport: my.transport}
		ref, err := files.Upload(ctx, "attachment.pdf", pdf, data)
		if err != nil {
			return nil, err
		}
		id, err := c.Encode([]any{p.Args["asset"], row["fileVersion"], ref.ID})
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "size": len(data)}, nil
	})
}
