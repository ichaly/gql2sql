package main

import (
	"context"
	"database/sql"
	"net"
	"net/smtp"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// 令牌摘要与待投递的密文在同一事务中写入。投递端只读取已提交且仍有效的请求。
func (my security) queueReset(ctx context.Context, r engine.Runner, d catalog.Dialect, email string) error {
	b := d.Bind
	rows, err := r.QueryContext(ctx, "SELECT id FROM app_accounts WHERE email="+b(1)+" AND password_hash IS NOT NULL AND status='active'", email)
	if err != nil {
		return err
	}
	var id string
	if rows.Next() {
		err = rows.Scan(&id)
	} else {
		err = rows.Err()
	}
	rows.Close()
	if err != nil || id == "" {
		return err
	}
	if _, err = r.ExecContext(ctx, "DELETE FROM app_sessions WHERE account_id="+b(1)+" AND kind='reset'", id); err != nil {
		return err
	}
	token := newToken()
	_, err = r.ExecContext(ctx, "INSERT INTO app_sessions(digest,account_id,kind,expires,delivery) VALUES("+b(1)+","+b(2)+",'reset',"+b(3)+","+b(4)+")", digest(token), id, time.Now().Add(15*time.Minute).Unix(), my.seal("reset:"+id, token))
	if err == nil {
		select {
		case my.wake <- struct{}{}:
		default:
		}
	}
	return err
}

func (my security) deliver(db *sql.DB, d catalog.Dialect) {
	// 示例宿主只用一条数据库连接，唤醒后的读取会等到写事务提交或回滚。
	// 启动时也扫描一次，以便恢复未完成的投递。空队列时不轮询。
	b := d.Bind
	for {
		var id, hash, email, payload string
		var retry int64
		now := time.Now()
		err := db.QueryRow("SELECT a.id,s.digest,a.email,s.delivery,s.retry_at FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE s.kind='reset' AND s.delivery IS NOT NULL AND s.expires>"+b(1)+" AND a.status='active' ORDER BY s.retry_at,s.expires LIMIT 1", now.Unix()).Scan(&id, &hash, &email, &payload, &retry)
		if err == sql.ErrNoRows {
			<-my.wake
			continue
		}
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		if wait := time.Until(time.Unix(retry, 0)); wait > 0 {
			select {
			case <-my.wake:
			case <-time.After(wait):
			}
			continue
		}
		token, err := my.open("reset:"+id, payload)
		if err == nil && digest(token) == hash && !strings.ContainsAny(email, "\r\n") && my.send(email, token) == nil {
			_, err = db.Exec("UPDATE app_sessions SET delivery=NULL WHERE digest="+b(1), hash)
		} else {
			_, err = db.Exec("UPDATE app_sessions SET retry_at="+b(1)+" WHERE digest="+b(2), time.Now().Add(30*time.Second).Unix(), hash)
		}
		if err != nil {
			time.Sleep(time.Second)
		}
	}
}

func (my security) send(email, token string) error {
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
	_, err = w.Write([]byte("From: " + sender + "\r\nTo: " + email + "\r\nSubject: gql2sql CMS - Password reset\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n密码重置码，15 分钟内有效。若非本人操作，请忽略。\r\nPassword reset code, expires in 15 minutes. Ignore if unsolicited.\r\n\r\n" + token + "\r\n"))
	if err != nil {
		return err
	}
	return w.Close()
}
