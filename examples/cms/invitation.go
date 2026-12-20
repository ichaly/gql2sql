package main

import (
	"context"
	"crypto/rand"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func (my security) invitation(d catalog.Dialect) engine.Action {
	return engine.Action{Resource: "AppAccounts", Type: gql.NewNonNull(gql.Boolean),
		Args: gql.FieldConfigArgument{
			"email":     {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(gql.String))), Description: "1 至 100 个邮箱。已激活和已停用的账号会跳过。"},
			"role":      {Type: gql.NewNonNull(gql.String)},
			"name":      {Type: gql.String, Description: "仅单人邀请时可填写。"},
			"inviteUrl": {Type: gql.String},
			"subject":   {Type: gql.String, Description: "邀请邮件主题，最多 120 个字符，不允许控制字符。"},
		},
		Run: func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
			role := a["role"].(string)
			link, err := my.inviteURLs.choose(a["inviteUrl"])
			if err != nil {
				return nil, err
			}
			subject, _ := a["subject"].(string)
			if utf8.RuneCountInString(subject) > 120 || strings.IndexFunc(subject, unicode.IsControl) >= 0 {
				return nil, unavailable
			}
			emails, _ := a["email"].([]any)
			name, _ := a["name"].(string)
			if len(emails) == 0 || len(emails) > 100 || len(emails) > 1 && name != "" {
				return nil, unavailable
			}
			names := make(map[string]string, len(emails))
			args := make([]any, 0, len(emails))
			for _, raw := range emails {
				email, label, err := accountInput(raw.(string), name)
				if err != nil {
					return nil, err
				}
				if _, ok := names[email]; !ok {
					names[email] = label
					args = append(args, email)
				}
			}
			// 按邮箱顺序锁定已有账号，重发只替换本租户待激活账号的邀请。
			rows, err := r.QueryContext(ctx, "SELECT email,id,tenant_id,status FROM app_accounts WHERE email IN "+catalog.BindRows(d, 1, len(args), 0)+" ORDER BY email"+rowLock(d), args...)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			ids := make([]string, 0, len(args))
			var pending []any
			for rows.Next() {
				var email, id, tenant, status string
				if err := rows.Scan(&email, &id, &tenant, &status); err != nil {
					return nil, err
				}
				delete(names, email)
				if tenant == g.Tenant && status == "invited" {
					ids = append(ids, id)
					pending = append(pending, id)
				}
			}
			if err := rows.Err(); err != nil {
				return nil, err
			}
			if len(pending) > 0 {
				marks := catalog.BindRows(d, 1, len(pending), 0)
				if _, err := r.ExecContext(ctx, "DELETE FROM app_sessions WHERE kind='invite' AND account_id IN "+marks, pending...); err != nil {
					return nil, err
				}
				if _, err := r.ExecContext(ctx, "UPDATE app_accounts SET role="+d.Bind(1)+" WHERE id IN "+catalog.BindRows(d, 1, len(pending), 1), append([]any{role}, pending...)...); err != nil {
					return nil, err
				}
			}
			if len(names) > 0 {
				values := make([]any, 0, 6*len(names))
				for _, raw := range args {
					email := raw.(string)
					if label, ok := names[email]; ok {
						id := rand.Text()
						ids = append(ids, id)
						values = append(values, id, g.Tenant, label, email, role, "invited")
					}
				}
				if _, err := r.ExecContext(ctx, "INSERT INTO app_accounts(id,tenant_id,name,email,role,status) VALUES "+catalog.BindRows(d, len(names), 6, 0), values...); err != nil {
					return nil, err
				}
			}
			return true, my.queueCodes(ctx, r, d, ids, "invite", mailOptions{link: link, subject: strings.TrimSpace(subject)}, 12*time.Hour)
		}}
}
