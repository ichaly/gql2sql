package main

import (
	"context"
	"database/sql"
	"mime"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/outbox"
)

// Each notification source uses the same outbox. Store only keys, never a
// second copy of a message or an address that could become stale.
const queueNotification = `INSERT INTO app_notification_mail(notification_id,account_id)
 SELECT NEW.id,id FROM app_accounts WHERE NEW.review_run IS NULL AND id=NEW.recipient AND tenant_id=NEW.tenant_id
 AND status='active' AND email IS NOT NULL AND email_notifications`

const cancelNotification = `(OLD.email_notifications AND NOT NEW.email_notifications)
 OR (OLD.status='active' AND NEW.status<>'active')
 OR OLD.tenant_id<>NEW.tenant_id OR COALESCE(NEW.email,'')<>COALESCE(OLD.email,'')`

func (my mailWake) insert(ctx context.Context, r engine.Runner, query string, args ...any) (sql.Result, error) {
	result, err := r.ExecContext(ctx, query, args...)
	if err == nil && my != nil {
		err = engine.AfterCommit(ctx, my.notify)
	}
	return result, err
}

var noticeQueries = []string{
	`query NoticeMail($id:ID!){notifications(id:$id){subject message articleId}}`,
	`query MentionNames($where:DashboardReadersWhere!){dashboardReaders(where:$where,limit:100){id name}}`,
}

func (my security) deliverNotifications(db *sql.DB, d catalog.Dialect, api *engine.Engine) {
	b := d.Bind
	queue := outbox.New[int64](db, d, "app_notification_mail", "notification_id")
	read := `SELECT a.email,a.ui_language,a.id,m.message_id
 FROM app_notification_mail m JOIN app_notifications n ON n.id=m.notification_id
 JOIN app_accounts a ON a.id=m.account_id AND a.tenant_id=n.tenant_id AND a.id=n.recipient
 WHERE a.email_notifications AND a.status='active' AND a.email IS NOT NULL AND m.notification_id=` + b(1) + " AND m.retry_at=" + b(2)
	done := "DELETE FROM app_notification_mail WHERE notification_id=" + b(1) + " AND retry_at=" + b(2)
	for {
		item, retry, err := queue.Take(context.Background(), 30*time.Second)
		if retry != 0 || err != nil {
			my.notices.ready(retry, err)
			continue
		}
		id, until := item.ID, item.Until
		var email, language, recipient, messageID string
		if err = db.QueryRow(read, id, until).Scan(&email, &language, &recipient, &messageID); err != nil || strings.ContainsAny(email, "\r\n") {
			continue
		}
		if my.sendNotice(db, api, id, until, recipient, email, language, messageID) == nil {
			_, _ = db.Exec(done, id, until)
		}
	}
}

// A revoked or missing notification is terminal. Other failures leave the
// task for retry. Read as the recipient without using cached results.
func (my security) sendNotice(db *sql.DB, api *engine.Engine, id, until int64, recipient, email, language, messageID string) error {
	ctx, cancel := context.WithTimeout(session{id: recipient}.context(context.Background()), 5*time.Second)
	defer cancel()
	result := api.ExecuteOn(ctx, db, "", "NoticeMail", map[string]any{"id": id})
	if len(result.Errors) > 0 {
		if len(result.Errors) == 1 && result.Errors[0].Message == engine.ErrFieldDenied.Error() {
			return nil
		}
		return result.Errors[0]
	}
	data, _ := result.Data.(map[string]any)
	rows, ok := data["notifications"].([]any)
	if !ok || len(rows) > 1 {
		return unavailable
	}
	if len(rows) == 0 {
		return nil
	}
	note := rows[0].(map[string]any)
	subject, _ := note["subject"].(string)
	body, _ := note["message"].(string)
	if note["articleId"] != nil {
		if subject == "mention" {
			body = mentionText(ctx, api, db, body, language)
		}
		if label, ok := mailSubjects[subject]; ok {
			subject = label.Zh
			if language == "en-US" {
				subject = label.En
			}
		}
	}
	if strings.ContainsAny(subject, "\r\n") {
		return unavailable
	}
	if body == "" {
		body = subject
	}
	var link string
	if my.publicURL != "" {
		link = my.publicURL + "#/notifications"
	}
	contentType, message, err := noticeMessage(subject, body, language, link)
	if err != nil {
		return err
	}
	if time.Now().Unix()+8 >= until {
		return unavailable
	}
	return my.sendMail(email, mime.BEncoding.Encode("UTF-8", subject), contentType, message, messageID)
}

var mailSubjects = map[string]struct{ Zh, En string }{
	"mention":      {"有人在评论中提及你", "You were mentioned in a comment"},
	"submitReview": {"已提交审核", "Submitted for review"},
	"rejectReview": {"审核驳回", "Review rejected"},
	"publish":      {"已发布", "Published"},
	"unpublish":    {"已撤回", "Unpublished"},
	"manual":       {"手动触发", "Manual trigger"},
}

// Use the same directory and token boundaries as the inbox. Missing or
// inaccessible accounts must never fall back to the internal key.
func mentionText(ctx context.Context, api *engine.Engine, db *sql.DB, body, language string) string {
	unknown := "未知用户"
	if language == "en-US" {
		unknown = "Unknown User"
	}
	names := map[string]string{}
	ids := []any{}
	for _, match := range mentionToken.FindAllStringSubmatch(body, -1) {
		id := match[1]
		if len(id) <= 32 && names[id] == "" {
			names[id] = unknown
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return body
	}
	result := api.ExecuteOn(ctx, db, "", "MentionNames", map[string]any{"where": map[string]any{"id": map[string]any{"in": ids}}})
	if len(result.Errors) == 0 {
		data, _ := result.Data.(map[string]any)
		rows, _ := data["dashboardReaders"].([]any)
		for _, row := range rows {
			user := row.(map[string]any)
			if name, _ := user["name"].(string); name != "" {
				names[user["id"].(string)] = name
			}
		}
	}
	return mentionToken.ReplaceAllStringFunc(body, func(token string) string {
		start := strings.IndexByte(token, '@') + 1
		if name := names[token[start:]]; name != "" {
			return token[:start] + name
		}
		return token
	})
}
