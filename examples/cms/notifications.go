package main

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/outbox"
	gql "github.com/gql-go/graphql"
)

// Always reauthorize all recipients, including replays. A receipt and the
// notification (including its mail trigger) commit in the same transaction.
func sendNotification(d catalog.Dialect, notices mailWake) engine.Action {
	active := "SELECT id FROM app_accounts WHERE tenant_id=" + d.Bind(1) + " AND status='active' AND id IN "
	const insert = "INSERT INTO app_notifications(tenant_id,recipient,sender,subject,message) VALUES "
	return engine.Action{Resource: "AppNotifications", Description: "向同一工作区的 1 至 100 位不同的活跃账号发送站内通知。", Type: gql.NewNonNull(gql.Boolean), Args: gql.FieldConfigArgument{
		"requestId":  {Type: gql.NewNonNull(gql.ID), Description: "同一次发送重试沿用原编号。新通知使用新编号，每个接收人只投递一次。"},
		"recipients": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(gql.ID)))},
		"subject":    {Type: gql.NewNonNull(gql.String)},
		"message":    {Type: gql.String},
	}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
		ids := args["recipients"].([]any)
		subject := strings.TrimSpace(args["subject"].(string))
		body, _ := args["message"].(string)
		body = strings.TrimSpace(body)
		if len(ids) == 0 || len(ids) > 100 || subject == "" || utf8.RuneCountInString(subject) > 120 || strings.IndexFunc(subject, unicode.IsControl) >= 0 || utf8.RuneCountInString(body) > 4000 || strings.ContainsRune(body, 0) {
			return nil, unavailable
		}
		key := args["requestId"].(string)
		tx, ok := r.(*sql.Tx)
		if !ok || strings.TrimSpace(key) == "" || len(key) > 128 || strings.IndexFunc(key, unicode.IsControl) >= 0 {
			return nil, unavailable
		}
		rows, err := tx.QueryContext(ctx, active+catalog.BindRows(d, 1, len(ids), 1)+" ORDER BY id"+rowLock(d), append([]any{g.Tenant}, ids...)...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		targets := make([]string, 0, len(ids))
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			targets = append(targets, id)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(targets) != len(ids) {
			return nil, unavailable
		}
		sender := ctx.Value(identity{}).(session).id
		event := digest(g.Tenant + "\x00" + sender + "\x00" + key)
		fresh, err := outbox.Claim(ctx, tx, d, "app_notification_receipts", event, digest(subject+"\x00"+body), targets)
		if err != nil {
			return nil, err
		}
		if len(fresh) == 0 {
			return true, nil
		}
		values := make([]any, 0, 5*len(fresh))
		for _, id := range fresh {
			values = append(values, g.Tenant, id, sender, subject, body)
		}
		result, err := notices.insert(ctx, tx, insert+catalog.BindRows(d, len(fresh), 5, 0), values...)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != int64(len(fresh)) {
			return nil, unavailable
		}
		return true, nil
	}}
}

// Use the sample's account keys. An address in free text is not a mention.
var mentionToken = regexp.MustCompile(`(?:^|[^\pL\pN_@.-])@([A-Za-z0-9_-]+)`)

type mentionSource struct {
	article    int64
	body       string
	recipients map[string]bool
}

func commentMentions(d catalog.Dialect, notices mailWake) engine.Extension {
	return func(s *engine.Schema) error {
		if s.ReadOnly() {
			return nil
		}
		comments, articles := s.Table("app_comments"), s.Table("app_articles")
		return s.OnWrite("app_comments", "新评论中用 @账号ID 提及能查看文章和评论的用户，同一条评论只通知每人一次。", engine.WriteHooks{AfterInsert: func(ctx context.Context, r engine.Runner, ids []any) error {
			sender, _ := ctx.Value(identity{}).(session)
			if sender.id == "" {
				return unavailable
			}
			rows, err := r.QueryContext(ctx, "SELECT id,article_id,body FROM app_comments WHERE tenant_id="+d.Bind(1)+" AND author="+d.Bind(2)+" AND id IN "+catalog.BindRows(d, 1, len(ids), 2)+" AND body LIKE '%@%' ORDER BY id", append([]any{sender.tenant, sender.id}, ids...)...)
			if err != nil {
				return err
			}
			defer rows.Close()
			sources := map[string]mentionSource{}
			accounts := map[string]*session{}
			var keys, parents []any
			for rows.Next() {
				var id int64
				var note mentionSource
				if err := rows.Scan(&id, &note.article, &note.body); err != nil {
					return err
				}
				for _, token := range mentionToken.FindAllStringSubmatch(note.body, -1) {
					name := token[1]
					if len(name) > 32 {
						continue
					}
					if note.recipients == nil {
						note.recipients = map[string]bool{}
					}
					note.recipients[name] = true
					if accounts[name] == nil {
						accounts[name] = new(session)
					}
					if len(accounts) > 100 {
						return unavailable
					}
				}
				if note.recipients != nil {
					sources[strconv.FormatInt(id, 10)] = note
					keys = append(keys, id)
					parents = append(parents, note.article)
				}
			}
			if err := rows.Err(); err != nil || len(accounts) == 0 {
				return err
			}
			viewers, err := mentionViewers(ctx, r, d, sender.tenant, accounts)
			if err != nil || len(viewers) == 0 {
				return err
			}
			visible, err := comments.VisibleKeys(ctx, r, keys, viewers, "body", "article_id")
			if err != nil {
				return err
			}
			readable, err := articles.VisibleKeys(ctx, r, parents, viewers)
			if err != nil {
				return err
			}
			var values []any
			for i, viewer := range viewers {
				recipient := viewer.Value(identity{}).(session).id
				allowed := map[string]bool{}
				for _, id := range readable[i] {
					allowed[fmt.Sprint(id)] = true
				}
				for _, id := range visible[i] {
					note := sources[fmt.Sprint(id)]
					if !note.recipients[recipient] || !allowed[strconv.FormatInt(note.article, 10)] {
						continue
					}
					values = append(values, sender.tenant, recipient, sender.id, note.article, id, "mention", note.body)
				}
			}
			const width = 7
			for batch := range slices.Chunk(values, 100*width) {
				if _, err := notices.insert(ctx, r, "INSERT INTO app_notifications(tenant_id,recipient,sender,article_id,comment_id,subject,message) VALUES "+catalog.BindRows(d, len(batch)/width, width, 0), batch...); err != nil {
					return err
				}
			}
			return nil
		}})
	}
}

func mentionViewers(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant string, accounts map[string]*session) ([]context.Context, error) {
	names := slices.Sorted(maps.Keys(accounts))
	args := []any{tenant}
	for _, name := range names {
		args = append(args, name)
	}
	actor := activeAccounts + "WHERE a.status='active' AND a.tenant_id=" + d.Bind(1) + " AND a.id IN " + catalog.BindRows(d, 1, len(names), 1)
	if err := readPolicies(ctx, r, actor, func(id string) *session { return accounts[id] }, args...); err != nil {
		return nil, err
	}
	var viewers []context.Context
	for _, name := range names {
		if who := accounts[name]; who.id != "" {
			viewers = append(viewers, who.context(ctx))
		}
	}
	return viewers, nil
}
