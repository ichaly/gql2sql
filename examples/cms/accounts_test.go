package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/pquerna/otp/totp"
)

func TestRecoveryBoundary(t *testing.T) {
	t.Setenv("CMS_SMTP_PORT", "2525")
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err = seed(db, "sqlite3"); err != nil {
		t.Fatal(err)
	}
	sec, err := newSecurity(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	d := sqlite.Dialect{}
	e, err := engine.New(t.Context(), db, d, config(d, sec, nil))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	admin := context.WithValue(ctx, identity{}, session{id: "admin"})
	invoke := func(ctx context.Context, q string, v map[string]any, ok bool) map[string]any {
		t.Helper()
		res := e.Execute(ctx, q, "", v)
		if (len(res.Errors) == 0) != ok {
			t.Fatal("unexpected action result", q)
		}
		if !ok {
			return nil
		}
		return res.Data.(map[string]any)
	}
	invitation := invoke(admin, `mutation{inviteUser(name:"Test",email:"reset@example.invalid",role:"reader")}`, nil, true)["inviteUser"]
	vars := map[string]any{"code": invitation, "password": rand.Text()}
	const reset = "mutation($code:String!,$password:String!){passwordReset(code:$code,password:$password)}"
	invoke(ctx, reset, vars, false)
	sessionToken := invoke(ctx, "mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}", vars, true)["acceptInvite"].(string)
	vars["code"] = sessionToken
	invoke(ctx, reset, vars, false)
	var account string
	if err := db.QueryRow("SELECT id FROM app_accounts WHERE email='reset@example.invalid'").Scan(&account); err != nil {
		t.Fatal(err)
	}
	const request = `mutation{passwordRequest(email:"reset@example.invalid")}`
	for _, expired := range []bool{true, false} {
		invoke(ctx, request, nil, true)
		var sealed string
		if err := db.QueryRow("SELECT delivery FROM app_sessions WHERE kind='reset'").Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		token, err := sec.open("reset:"+account, sealed)
		if err != nil || token == sealed {
			t.Fatal("invalid sealed reset")
		}
		if expired {
			if _, err = db.Exec("UPDATE app_sessions SET expires=0 WHERE kind='reset'"); err != nil {
				t.Fatal(err)
			}
		} else {
			for _, state := range []string{"suspended", "active"} {
				invoke(admin, `mutation($id:ID!,$state:String!){accounts(id:$id,update:{status:$state}){id}}`, map[string]any{"id": account, "state": state}, true)
			}
		}
		vars["code"] = token
		invoke(ctx, reset, vars, false)
	}
}

func TestEnrollmentBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cms.db")
	sec, err := newSecurity(path)
	if err != nil {
		t.Fatal(err)
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "cms", AccountName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ticket := func(deadline time.Time) string {
		return sec.seal("enroll:one", strconv.FormatInt(deadline.Unix(), 10)+":"+key.Secret())
	}
	secret := sec.seal("factor:account", key.Secret())
	restarted, err := newSecurity(path)
	if err != nil {
		t.Fatal(err)
	}
	if value, err := restarted.open("factor:account", secret); err != nil || value != key.Secret() {
		t.Fatal("failed to reopen factor")
	}
	if _, err := restarted.open("factor:another", secret); err == nil {
		t.Fatal("cross-account reuse")
	}
	code, err := totp.GenerateCode(key.Secret(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ hash, ticket string }{{"one", ticket(now.Add(-time.Minute))}, {"two", ticket(now.Add(time.Minute))}, {"one", secret}} {
		if err := sec.enable(t.Context(), nil, sqlite.Dialect{}, session{hash: test.hash}, test.ticket, code); err == nil {
			t.Fatal("enrollment accepted")
		}
	}
}
