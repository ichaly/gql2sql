package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"mime"
	"net"
	"net/smtp"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func accountID(ctx context.Context, r engine.Runner, query string, args ...any) (string, error) {
	rows, err := r.QueryContext(ctx, query, args...)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		return "", rows.Err()
	}
	var id string
	err = rows.Scan(&id)
	return id, err
}

// 令牌摘要与待投递的密文在同一事务中写入。投递端只读取已提交且仍有效的请求。
func (my security) queueReset(ctx context.Context, r engine.Runner, d catalog.Dialect, email string) error {
	b := d.Bind
	id, err := accountID(ctx, r, "SELECT id FROM app_accounts WHERE email="+b(1)+" AND password_hash IS NOT NULL AND status='active'", email)
	if err != nil || id == "" {
		return err
	}
	if _, err = r.ExecContext(ctx, "DELETE FROM app_sessions WHERE account_id="+b(1)+" AND kind='reset'", id); err != nil {
		return err
	}
	return my.queueCodes(ctx, r, d, []string{id}, "reset", mailOptions{}, 15*time.Minute)
}

type mailOptions struct{ link, subject string }

func (my security) queueCodes(ctx context.Context, r engine.Runner, d catalog.Dialect, ids []string, kind string, mail mailOptions, ttl time.Duration) error {
	if len(ids) == 0 {
		return nil
	}
	expires := time.Now().Add(ttl).Unix()
	args := make([]any, 0, len(ids)*5)
	for _, id := range ids {
		token := newToken()
		payload := token
		if mail.subject != "" {
			payload += "\n" + mail.subject
		}
		args = append(args, digest(token), id, kind, expires, my.seal(kind+":"+id+mail.link, payload))
	}
	_, err := r.ExecContext(ctx, "INSERT INTO app_sessions(digest,account_id,kind,expires,delivery) VALUES "+catalog.BindRows(d, len(ids), 5, 0), args...)
	if err != nil {
		return err
	}
	return engine.AfterCommit(ctx, my.wake.notify)
}

type registration struct {
	email, name, first, last, hash, link string
	role                                 *string
}

func (my security) registerAccount(ctx context.Context, r engine.Runner, d catalog.Dialect, input registration) error {
	email, link := input.email, input.link
	b := d.Bind
	// 只为新邮箱设置状态，切换模式或重发不能激活、覆盖已有账号。
	status := "active"
	if link != "" {
		status = "unverified"
	}
	_, err := r.ExecContext(ctx, "INSERT INTO app_accounts(id,tenant_id,name,email,password_hash,role,status,first_name,last_name) SELECT "+b(1)+",'A',"+b(2)+","+b(3)+","+b(4)+","+b(5)+","+b(6)+",NULLIF("+b(7)+",''),NULLIF("+b(8)+",'') WHERE NOT EXISTS(SELECT 1 FROM app_accounts WHERE email="+b(9)+")", rand.Text(), input.name, email, input.hash, input.role, status, input.first, input.last, email)
	if err != nil || status == "active" {
		return err
	}
	id, err := accountID(ctx, r, "SELECT id FROM app_accounts WHERE email="+b(1)+" AND tenant_id='A' AND status='unverified'", email)
	if err != nil || id == "" {
		return err
	}
	if _, err = r.ExecContext(ctx, "DELETE FROM app_sessions WHERE account_id="+b(1)+" AND kind='register'", id); err != nil {
		return err
	}
	return my.queueCodes(ctx, r, d, []string{id}, "register", mailOptions{link: link}, 15*time.Minute)
}

type mailWake chan struct{}

func (my mailWake) notify() {
	select {
	case my <- struct{}{}:
	default:
	}
}

// Empty queues sleep until commit. Earlier work interrupts a pending retry.
func (my mailWake) ready(retry int64, err error) bool {
	if err == sql.ErrNoRows {
		<-my
	} else if err != nil {
		time.Sleep(time.Second)
	} else if wait := time.Until(time.Unix(retry, 0)); wait > 0 {
		select {
		case <-my:
		case <-time.After(wait):
		}
	} else {
		return true
	}
	return false
}

func (my security) deliver(db *sql.DB, d catalog.Dialect) {
	// 事务成功提交后唤醒。连续提交的通知合并后一次排空待发邮件。
	// 启动时也扫描一次，以便恢复未完成的投递。空队列时不轮询。
	b := d.Bind
	pending := "SELECT s.kind,a.id,s.digest,a.email,s.delivery,s.retry_at,s.expires FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE s.delivery IS NOT NULL AND s.expires>" + b(1) + " AND ((s.kind='reset' AND a.status='active')"
	if len(my.inviteURLs) > 0 {
		pending += " OR (s.kind='invite' AND a.status='invited')"
	}
	if len(my.registerURLs) > 0 {
		pending += " OR (s.kind='register' AND a.tenant_id='A' AND a.status='unverified')"
	}
	pending += ") ORDER BY 6,7 LIMIT 1"
	for {
		var kind, id, hash, email, payload string
		var expires int64
		var retry int64
		now := time.Now()
		err := db.QueryRow(pending, now.Unix()).Scan(&kind, &id, &hash, &email, &payload, &retry, &expires)
		if !my.wake.ready(retry, err) {
			continue
		}
		token, mail, err := my.delivery(kind, id, payload)
		if err == nil && digest(token) == hash && !strings.ContainsAny(email, "\r\n") && my.send(kind, email, mail, token) == nil {
			_, err = db.Exec("UPDATE app_sessions SET delivery=NULL WHERE digest="+b(1), hash)
		} else {
			_, err = db.Exec("UPDATE app_sessions SET retry_at="+b(1)+" WHERE digest="+b(2), time.Now().Add(30*time.Second).Unix(), hash)
		}
		if err != nil {
			time.Sleep(time.Second)
		}
	}
}

// A queued link must remain on its original allowlist until delivery.
func (my security) delivery(kind, id, payload string) (string, mailOptions, error) {
	scope := kind + ":" + id
	var links accountLinks
	switch kind {
	case "invite":
		links = my.inviteURLs
	case "register":
		links = my.registerURLs
	case "reset":
		links = accountLinks{""}
	}
	for _, link := range links {
		if value, err := my.open(scope+link, payload); err == nil {
			token, subject, _ := strings.Cut(value, "\n")
			return token, mailOptions{link: link, subject: subject}, nil
		}
	}
	return "", mailOptions{}, unavailable
}

func (my security) send(kind, email string, mail mailOptions, token string) error {
	subject, body := "Password reset", "密码重置码，15 分钟内有效。若非本人操作，请忽略。\r\nPassword reset code, expires in 15 minutes. Ignore if unsolicited.\r\n\r\n"+token
	if kind == "invite" {
		subject = "Account invitation"
		body = "你收到了工作台邀请。请在 12 小时内设置密码。若不认识邀请人，请忽略。\r\nAccept your invitation within 12 hours. Ignore if unexpected.\r\n\r\n" + mail.link + "#/~invite/" + token
	} else if kind == "register" {
		subject = "Verify email"
		body = "请在 15 分钟内打开链接确认注册。若非本人操作，请忽略。\r\nVerify your registration within 15 minutes. Ignore if unsolicited.\r\n\r\n" + mail.link + "#/~verify/" + token
	}
	if mail.subject != "" {
		subject = mime.BEncoding.Encode("UTF-8", mail.subject)
	} else {
		subject = "gql2sql CMS - " + subject
	}
	return my.sendMail(email, subject, "text/plain; charset=UTF-8", body, rand.Text())
}

func (my security) sendMail(email, subject, contentType, body, messageID string) error {
	const sender = "cms@localhost"
	conn, err := net.DialTimeout("tcp", my.smtp, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	c, err := smtp.NewClient(conn, "localhost")
	if err != nil {
		return err
	}
	defer c.Close()
	if err = c.Mail(sender); err != nil {
		return err
	}
	if err = c.Rcpt(email); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	_, err = w.Write([]byte("Message-ID: <" + digest(messageID) + "@localhost>\r\nFrom: " + sender + "\r\nTo: " + email + "\r\nSubject: " + subject + "\r\nMIME-Version: 1.0\r\nContent-Type: " + contentType + "\r\n\r\n" + body + "\r\n"))
	if err != nil {
		return err
	}
	return w.Close()
}
