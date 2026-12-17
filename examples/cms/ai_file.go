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

type fileBinder func(session, string, []any) (ai.FileReferences, error)

func (my *generation) registerFile(s *engine.Schema, cfg *engine.Config, db *sql.DB) (fileBinder, error) {
	if my.endpoint != ai.OpenAIChat || strings.TrimSpace(my.key) == "" {
		return nil, nil
	}
	t := s.Table("app_assets")
	if t == nil {
		return nil, unavailable
	}
	// Recheck the original read grant and version without fetching the bytes again.
	lookup, err := t.Lookup([]string{"file_data", "file_version", "mime_type"}, "file_version", func(d catalog.Dialect) string {
		return d.Quote("id") + "," + d.Quote("file_version") + "," + d.Quote("mime_type")
	})
	if err != nil {
		return nil, err
	}
	factory := s.Cursors("aiFileUpload")
	cursor := func(owner string) (*engine.Cursor, error) { return factory([]string{owner, my.endpoint, my.model}) }
	authenticate := cfg.Authenticate
	const pdf = "application/pdf"
	verify := func(ctx context.Context, keys []engine.LookupKey, versions map[string]string) error {
		fresh, err := authenticate(ctx, db)
		if err != nil || fresh == nil {
			return unavailable
		}
		rows, err := lookup(fresh, db, keys)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var id, version, media string
			if err := rows.Scan(&id, &version, &media); err != nil {
				return err
			}
			if v, ok := versions[id]; !ok || v != version || media != pdf {
				return unavailable
			}
			n++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if n != len(keys) {
			return unavailable
		}
		return ctx.Err()
	}
	bind := func(actor session, owner string, tokens []any) (ai.FileReferences, error) {
		if len(tokens) == 0 || len(tokens) > ai.MaxAttachments {
			return nil, unavailable
		}
		c, err := cursor(owner)
		if err != nil {
			return nil, err
		}
		keys := make([]engine.LookupKey, len(tokens))
		ids := make([]string, len(tokens))
		versions := make(map[string]string, len(tokens))
		for i, token := range tokens {
			v, err := c.Decode(token.(string), 3)
			if err != nil {
				return nil, unavailable
			}
			id, version := v[0].(string), v[1].(string)
			if _, ok := versions[id]; ok {
				return nil, unavailable
			}
			versions[id] = version
			keys[i] = engine.LookupKey{ID: id, Value: version}
			ids[i] = v[2].(string)
		}
		return func(ctx context.Context) ([]string, error) {
			if err := verify(context.WithValue(actor.context(ctx), toolOwner{}, owner), keys, versions); err != nil {
				return nil, err
			}
			return ids, nil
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
		const doc = `query Attach($asset:ID!,$version:String!){assets(where:{id:{eq:$asset},fileVersion:{eq:$version},mimeType:{eq:"application/pdf"}}){id fileData fileVersion mimeType}}`
		res := my.api.Execute(ctx, doc, "", p.Args)
		if len(res.Errors) != 0 {
			return nil, unavailable
		}
		assets, _ := res.Data.(map[string]any)["assets"].([]any)
		if len(assets) != 1 {
			return nil, unavailable
		}
		row := assets[0].(map[string]any)

		value, _ := row["fileData"].(string)
		encoded, ok := strings.CutPrefix(value, "data:"+pdf+";base64,")
		if !ok || row["mimeType"] != pdf || row["fileVersion"] != p.Args["version"] || len(encoded) > base64.StdEncoding.EncodedLen(maxFile) || digest(value) != row["fileVersion"] {
			return nil, unavailable
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(data) > maxFile || fileType(data) != pdf {
			return nil, unavailable
		}
		asset, version := row["id"].(string), row["fileVersion"].(string)
		if err := verify(ctx, []engine.LookupKey{{ID: asset, Value: version}}, map[string]string{asset: version}); err != nil {
			return nil, unavailable
		}
		files := ai.Files{Provider: "openai", Key: my.key, Transport: my.transport}
		ref, err := files.Upload(ctx, "attachment.pdf", pdf, data)
		if err != nil {
			return nil, err
		}
		id, err := c.Encode([]any{asset, version, ref.ID})
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "size": len(data)}, nil
	})
}
