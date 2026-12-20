package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/pquerna/otp/totp"
)

func TestRecoveryBoundary(t *testing.T) {
	for _, inactive := range []string{"draft", "archived", "suspended"} {
		t.Run(inactive, func(t *testing.T) { testRecoveryBoundary(t, inactive) })
	}
}

func testRecoveryBoundary(t *testing.T, inactive string) {
	t.Setenv("CMS_ADMIN_TOKEN", rand.Text())
	t.Setenv("CMS_INVITE_URLS", "https://studio.example.invalid/")
	t.Setenv("CMS_SMTP_PORT", "2525")
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err = seed(db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	sec, err := newSecurity(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	d := sqlite.Dialect{}
	e, err := engine.New(t.Context(), db, d, config(db, d, sec, nil))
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
	if invoke(admin, `mutation{inviteUser(email:"reset@example.invalid",role:"reader")}`, nil, true)["inviteUser"] != true {
		t.Fatal("missing invite acknowledgement")
	}
	var account, payload string
	if err := db.QueryRow("SELECT account_id,delivery FROM app_sessions WHERE kind='invite'").Scan(&account, &payload); err != nil {
		t.Fatal(err)
	}
	invitation, mail, err := sec.delivery("invite", account, payload)
	if err != nil || mail.link != sec.inviteURLs[0] || mail.subject != "" {
		t.Fatal("invalid invitation")
	}
	password := rand.Text()
	vars := map[string]any{"code": invitation, "password": password}
	const reset = "mutation($code:String!,$password:String!){passwordReset(code:$code,password:$password)}"
	invoke(ctx, reset, vars, false)
	if invoke(ctx, "mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}", vars, true)["acceptInvite"] != true {
		t.Fatal("missing activation acknowledgement")
	}
	vars["code"] = invoke(ctx, `mutation($password:String!){login(email:"reset@example.invalid",password:$password)}`, map[string]any{"password": password}, true)["login"]
	invoke(ctx, reset, vars, false)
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
			for _, state := range []string{inactive, "active"} {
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

func TestRoleRestrictions(t *testing.T) {
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	cfg := config(db, d, security{}, nil)
	cfg.Refresh = 20 * time.Millisecond
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	hash := digest(rand.Text())
	if _, err = db.Exec("INSERT INTO app_sessions(digest,account_id,kind,expires) VALUES("+d.Bind(1)+",'editor','session',"+d.Bind(2)+")", hash, time.Now().Unix()+600); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_sessions WHERE digest="+d.Bind(1), hash)
	admin := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, session{hash: hash}), 5*time.Second)
	defer cancel()
	stream, err := api.Subscribe(ctx, `subscription{products{countRows}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-stream; first == nil || len(first.Errors) > 0 {
		t.Fatal(first)
	}
	const clear = `mutation{restrictions(where:{role:{eq:"editor"},collection:{in:["products","articles"]}},delete:true){id}}`
	var count int
	if err = db.QueryRow("SELECT count(*) FROM app_restrictions WHERE tenant_id='A' AND role='editor' AND collection IN ('products','articles')").Scan(&count); err != nil || count != 0 {
		t.Fatal("expected unrestricted editor fixture", err)
	}
	defer api.Execute(admin, clear, "", nil)
	for _, operation := range []string{"aggregate", "create", "delete", "update"} {
		res := api.Execute(admin, `mutation($op:String!){restrictions(insert:{role:"editor",collection:"products",operation:$op}){id}}`, "", map[string]any{"op": operation})
		if len(res.Errors) > 0 {
			t.Fatal(res.Errors)
		}
	}
	if res := api.Execute(admin, `mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"update"}){id}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if last := <-stream; last == nil || len(last.Errors) != 1 || last.Errors[0].Message != "access denied" {
		t.Fatal(last)
	}
	if _, open := <-stream; open || ctx.Err() != nil {
		t.Fatal("subscription still open")
	}
	for _, doc := range []string{
		`mutation{products(insert:{name:"denied",price:5}){id}}`,
		`mutation{products(id:1,delete:true){id}}`,
		`{products{countRows}}`,
		`{categories{products{countRows}}}`,
		`mutation{setProductTags(changes:[{id:1,ids:[]}])}`,
		`mutation{submitReview(id:1)}`,
		`mutation{promoteVersion(id:1,title:"denied")}`,
	} {
		if res := api.Execute(ctx, doc, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
			t.Fatal(doc, res)
		}
	}
	if res := api.Execute(ctx, `{products(id:1){name}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if res := api.Execute(admin, clear, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if res := api.Execute(ctx, `{products{countRows}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	stream, err = api.Subscribe(ctx, `subscription{products{price}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-stream; first == nil || len(first.Errors) > 0 {
		t.Fatal(first)
	}
	if res := api.Execute(admin, `mutation{restrictions(insert:{role:"editor",collection:"products",operation:"access",fieldName:"price"}){id}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if last := <-stream; last == nil || len(last.Errors) != 1 || last.Errors[0].Message != "access denied" {
		t.Fatal(last)
	}
	if _, open := <-stream; open || ctx.Err() != nil {
		t.Fatal("restricted price subscription still open")
	}
	// Changing a row scope refreshes the snapshot without closing the stream.
	stream, err = api.Subscribe(ctx, `subscription{products(id:1){id}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(expected int) {
		t.Helper()
		got := <-stream
		if got == nil || len(got.Errors) > 0 || len(got.Data.(map[string]any)["products"].([]any)) != expected {
			t.Fatal(expected, got)
		}
	}
	snapshot(1)
	// The product scope also changes which categories pass a relation filter.
	pages := map[string]string{
		"products":   `query($after:ID){products(limit:1,after:$after){cursor}}`,
		"categories": `query($after:ID){categories(where:{products:{id:{in:[1,2]}}},limit:1,after:$after){cursor}}`,
	}
	cursors := map[string]any{}
	for root, doc := range pages {
		first := api.Execute(ctx, doc, "", nil)
		if len(first.Errors) > 0 {
			t.Fatal(first.Errors)
		}
		rows := first.Data.(map[string]any)[root].([]any)
		if len(rows) != 1 {
			t.Fatal(root, rows)
		}
		cursors[root] = rows[0].(map[string]any)["cursor"]
	}
	if res := api.Execute(admin, `mutation{restrictions(insert:{role:"editor",collection:"products",operation:"scope",category:{connect:2}}){id}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	snapshot(0)
	for root, doc := range pages {
		if res := api.Execute(ctx, doc, "", map[string]any{"after": cursors[root]}); len(res.Errors) != 1 || res.Errors[0].Message != "invalid or out-of-scope cursor" {
			t.Fatal(root, res)
		}
	}
	if res := api.Execute(admin, clear, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	snapshot(1)
}

func TestRestrictionBatch(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	check := func(doc string, n int) {
		t.Helper()
		res := api.ExecuteOn(ctx, tx, doc, "", nil)
		if len(res.Errors) != 0 || len(res.Data.(map[string]any)["restrictions"].([]any)) != n {
			t.Fatal(doc, res)
		}
	}
	check(`mutation{restrictions(insert:[
 {id:801,role:"publisher",collection:"tags",operation:"create"},
 {id:802,role:"publisher",collection:"tags",operation:"delete"}]){id}}`, 2)
	check(`{restrictions(id:801){role collection operation}}`, 1)
	check(`mutation{restrictions(id:801,update:{operation:"update"}){id}}`, 1)
	const batch = `mutation{restrictions(changes:[
 {id:801,expected:{operation:{eq:"update"}},patch:{operation:"aggregate"}},
 {id:802,expected:{operation:{eq:"delete"}},patch:{collection:"authors"}}]){id}}`
	check(batch, 2)
	if res := api.ExecuteOn(ctx, tx, batch, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "change target unavailable" {
		t.Fatal(res)
	}
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM app_restrictions WHERE tenant_id='A' AND role='publisher' AND ((id=801 AND operation='aggregate') OR (id=802 AND collection='authors'))").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	check(`{restrictions(where:{id:{in:[801,802]}}){id}}`, 2)
	check(`mutation{restrictions(id:801,delete:true){id}}`, 1)
	check(`{restrictions(id:801){id}}`, 0)
	check(`mutation{restrictions(insert:[
 {id:811,role:"editor",collection:"articles",operation:"update",fieldName:"body"},
 {id:812,role:"editor",collection:"articles",operation:"update",fieldName:"status"},
 {id:813,role:"editor",collection:"products",operation:"create",fieldName:"weightGrams"}]){id}}`, 3)
	editor := context.WithValue(t.Context(), identity{}, session{id: "editor"})
	for _, doc := range []string{
		`mutation{promoteVersion(id:1,title:"denied")}`,
		`mutation{submitReview(id:1)}`,
		`mutation{articles(id:1,update:{body:"denied"}){id}}`,
		`mutation{products(insert:{name:"blocked",price:10,specs:{weightGrams:12}}){id}}`,
	} {
		if res := api.ExecuteOn(editor, tx, doc, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
			t.Fatal(doc, res)
		}
	}
	if res := api.ExecuteOn(editor, tx, `mutation{products(insert:{name:"allowed",price:10,specs:{material:"paper"}}){id}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if err = tx.QueryRow("SELECT count(*) FROM app_products WHERE name IN ('blocked','allowed') AND tenant_id='A'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}

	check(`mutation{restrictions(insert:[
 {id:821,role:"editor",collection:"articles",operation:"access",fieldName:"body"},
 {id:822,role:"editor",collection:"products",operation:"access",fieldName:"stock"},
 {id:823,role:"editor",collection:"products",operation:"access",fieldName:"weightGrams"},
 {id:824,role:"editor",collection:"products",operation:"access",fieldName:"categoryId"}]){id}}`, 4)
	for _, doc := range []string{
		`mutation{forkVersion(id:1,name:"blocked")}`,
		`{versions{title}}`, `{activity{body}}`, `{lowStock{countRows}}`,
		`{products{weightGrams}}`, `{products{sumWeightGrams}}`,
		`{products{category{name}}}`, `{categories{products{id}}}`,
		`mutation{products(changes:[{id:1,expected:{stock:{eq:1}},patch:{price:5}}]){id}}`,
		`mutation{products(where:{stock:{gt:1}},update:{price:10}){id}}`,
	} {
		if res := api.ExecuteOn(editor, tx, doc, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
			t.Fatal(doc, res)
		}
	}
	if res := api.ExecuteOn(editor, tx, `{products{price material} articles{title} activity{title}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}

	publisher := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	const share = `mutation{saveShare(collection:"products",item:1,name:"Access",starts:0,ends:0,limit:0)}`
	saved := api.ExecuteOn(publisher, tx, share, "", nil)
	if len(saved.Errors) != 0 {
		t.Fatal(saved.Errors)
	}
	key := saved.Data.(map[string]any)["saveShare"].(string)
	open := `mutation{accessShare(id:"` + key + `")}`
	opened := api.ExecuteOn(t.Context(), tx, open, "", nil)
	if len(opened.Errors) > 0 {
		t.Fatal(opened.Errors)
	}
	guest := context.WithValue(t.Context(), identity{}, session{share: digest(opened.Data.(map[string]any)["accessShare"].(string))})
	const read = `{products(id:1){price}}`
	if res := api.ExecuteOn(guest, tx, read, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	check(`mutation{restrictions(insert:{id:825,role:"publisher",collection:"products",operation:"access",fieldName:"price"}){id}}`, 1)
	if len(api.ExecuteOn(publisher, tx, share, "", nil).Errors) == 0 || len(api.ExecuteOn(t.Context(), tx, open, "", nil).Errors) == 0 || len(api.ExecuteOn(guest, tx, read, "", nil).Errors) == 0 {
		t.Fatal("share bypassed access rule")
	}
	check(`mutation{restrictions(id:825,delete:true){id}}`, 1)
	if res := api.ExecuteOn(guest, tx, read, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}

	check(`mutation{restrictions(insert:{id:826,role:"publisher",collection:"products",operation:"scope",category:{connect:2}}){id}}`, 1)
	if len(api.ExecuteOn(publisher, tx, share, "", nil).Errors) == 0 || len(api.ExecuteOn(t.Context(), tx, open, "", nil).Errors) == 0 || len(api.ExecuteOn(guest, tx, read, "", nil).Errors) == 0 {
		t.Fatal("out-of-scope share")
	}
	for _, stale := range []string{
		`{connect:3,expected:{name:{eq:"旅行"}}}`,
		`{connect:4,expected:{name:{eq:"摄影"}}}`,
	} {
		res := api.ExecuteOn(ctx, tx, `mutation{restrictions(id:826,update:{category:`+stale+`}){id}}`, "", nil)
		if len(res.Errors) != 1 || res.Errors[0].Message != "relation target unavailable" || res.Data != nil {
			t.Fatal(res.Errors, res.Data)
		}
		if err = tx.QueryRow("SELECT category_id FROM app_restrictions WHERE tenant_id='A' AND id=826").Scan(&count); err != nil || count != 2 {
			t.Fatal(err, count)
		}
	}
	check(`mutation{restrictions(id:826,update:{category:{connect:3,expected:{name:{eq:"生活"}}}}){id}}`, 1)
	if err = tx.QueryRow("SELECT category_id FROM app_restrictions WHERE tenant_id='A' AND id=826").Scan(&count); err != nil || count != 3 {
		t.Fatal(err, count)
	}
	check(`mutation{restrictions(id:826,update:{category:{connect:3}}){id}}`, 1)
	if res := api.ExecuteOn(guest, tx, read, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if res := api.ExecuteOn(publisher, tx, share, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if res := api.ExecuteOn(publisher, tx, `mutation{products(insert:{name:"scoped",price:2}){id}}`, "", nil); len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	if err = tx.QueryRow("SELECT count(*) FROM app_products WHERE name='scoped' AND category_id=3 AND tenant_id='A'").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	check(`mutation{restrictions(insert:{id:827,role:"editor",collection:"comments",operation:"scope"}){id}}`, 1)
	for _, user := range []context.Context{editor, publisher} {
		if res := api.ExecuteOn(user, tx, `mutation{comments(insert:{article:{connect:1},body:"scoped comment"}){id}}`, "", nil); len(res.Errors) > 0 {
			t.Fatal(res.Errors)
		}
	}
	const own = `{comments(where:{body:{eq:"scoped comment"}}){author} articles(id:1){comments(where:{body:{eq:"scoped comment"}}){countRows}}}`
	result := api.ExecuteOn(editor, tx, own, "", nil)
	if len(result.Errors) > 0 {
		t.Fatal(result.Errors)
	}
	data := result.Data.(map[string]any)
	rows := data["comments"].([]any)
	nested := data["articles"].([]any)[0].(map[string]any)["comments"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["author"] != "editor" || nested[0].(map[string]any)["countRows"] != "1" {
		t.Fatal(data)
	}
}

func TestNotificationMail(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor"})
	sec := security{}
	for _, enabled := range []bool{false, true} {
		if enabled {
			sec.smtp = "localhost"
			sec.notices = make(mailWake, 1)
		}
		api, err := engine.New(ctx, db, d, config(db, d, sec, nil))
		if err != nil {
			t.Fatal(err)
		}
		info, err := api.Introspect(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{"emailNotifications": enabled, "setEmailNotifications": enabled, "notificationMail": false, "appNotificationMail": false, "notificationReceipts": false, "appNotificationReceipts": false} {
			if strings.Contains(string(info), `"name":"`+name+`"`) != want {
				t.Fatal(name, enabled)
			}
		}
		if !enabled {
			continue
		}
		notices, err := api.WithDocuments(noticeQueries)
		if err != nil {
			t.Fatal(err)
		}
		const send = `sendNotification(requestId:"commit-test",recipients:["reader"],subject:"Commit test")`
		if res := notices.Execute(ctx, "mutation{"+send+"}", "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "unregistered document" || res.Data != nil || len(sec.notices) != 0 {
			t.Fatal(res.Errors, len(sec.notices))
		}
		if res := api.Execute(ctx, `mutation{a:`+send+` b:sendNotification(requestId:"fail",recipients:[],subject:"Fail")}`, "", nil); len(res.Errors) != 1 || res.Data != nil || len(sec.notices) != 0 {
			t.Fatal(res.Errors, len(sec.notices))
		}
		if res := api.Execute(ctx, "mutation{"+send+"}", "", nil); len(res.Errors) != 0 || len(sec.notices) != 1 {
			t.Fatal(res.Errors, len(sec.notices))
		}
		<-sec.notices
		checkReplay := func(want int) {
			t.Helper()
			res := api.Execute(ctx, "mutation{"+send+"}", "", nil)
			if len(res.Errors) != 0 || len(sec.notices) != 0 {
				t.Fatal(res.Errors, len(sec.notices))
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM app_notifications WHERE recipient='reader' AND subject='Commit test'").Scan(&n); err != nil || n != want {
				t.Fatal(n, err)
			}
		}
		checkReplay(1)
		if _, err = db.Exec("DELETE FROM app_notifications WHERE recipient='reader' AND subject='Commit test'"); err != nil {
			t.Fatal(err)
		}
		checkReplay(0)
	}
}

func TestAccountLanguage(t *testing.T) {
	db, d := storageDB(t)
	ctx := t.Context()
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	hash := digest(rand.Text())
	if _, err = tx.ExecContext(ctx, "INSERT INTO app_sessions(digest,account_id,kind,expires) VALUES("+d.Bind(1)+",'editor','session',"+d.Bind(2)+")", hash, time.Now().Unix()+600); err != nil {
		t.Fatal(err)
	}
	caller := context.WithValue(ctx, identity{}, session{hash: hash})
	all := &queryCounter{Runner: tx, match: []string{"app_accounts"}}
	prefs := &queryCounter{Runner: all, match: []string{"ui_language"}}
	for _, doc := range []string{"{currentAccount}", "{currentAccount accountPreferences{language lastPage}}"} {
		r := api.ExecuteOn(caller, prefs, doc, "", nil)
		if len(r.Errors) > 0 || r.Data.(map[string]any)["currentAccount"] != "editor" {
			t.Fatal(r)
		}
		if doc == "{currentAccount}" && (all.queries != 1 || prefs.queries != 0) {
			t.Fatal("unexpected preference lookup", all.queries, prefs.queries)
		}
	}
	if all.queries != 3 || prefs.queries != 1 {
		t.Fatal(all.queries, prefs.queries)
	}
	// The same registered table serves personal and administrative requests.
	for _, doc := range []string{
		"{accounts{role}}",
		"{accounts{themeOverrides lightPrimary}}",
		"{accounts(orderBy:{status:asc}){id}}",
		"{accounts(where:{role:{eq:\"editor\"}}){id}}",
		"mutation{accounts(id:\"editor\",update:{role:\"publisher\",title:\"blocked\"}){id}}",
		"mutation{accounts(id:\"editor\",update:{status:\"suspended\"}){id}}",
		"mutation{accounts(id:\"editor\",update:{name:\"blocked\"}){id}}",
	} {
		if r := api.ExecuteOn(caller, tx, doc, "", nil); len(r.Errors) == 0 {
			t.Fatal("accepted restricted profile access", doc)
		}
	}
	counter := &queryCounter{Runner: tx, match: []string{"app_accounts"}}
	read := api.ExecuteOn(caller, counter, `{accounts{id name firstName lastName title location description avatarId avatar{id name}} total:accounts{countRows}}`, "", nil)
	if len(read.Errors) > 0 || counter.queries != 2 {
		t.Fatal(read.Errors, counter.queries)
	}
	rows := read.Data.(map[string]any)["accounts"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["id"] != "editor" {
		t.Fatal(rows)
	}
	write := api.ExecuteOn(caller, tx, `mutation{accounts(where:{id:{in:["editor","reader","other"]}},update:{firstName:"明",lastName:"张",title:"Author",location:"上海",description:"笔记"}){id title}}`, "", nil)
	if len(write.Errors) > 0 || len(write.Data.(map[string]any)["accounts"].([]any)) != 1 {
		t.Fatal(write.Errors, write.Data)
	}
	var n int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_accounts WHERE id='editor' AND first_name='明' AND last_name='张' AND title='Author' AND location='上海' AND description='笔记'
 AND NOT EXISTS (SELECT 1 FROM app_accounts WHERE id IN ('reader','other') AND (title IS NOT NULL OR first_name IS NOT NULL OR last_name IS NOT NULL))`).Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	cleared := api.ExecuteOn(caller, tx, `mutation{accounts(id:"editor",update:{firstName:null,lastName:null,description:null}){firstName lastName description}}`, "", nil)
	if len(cleared.Errors) > 0 {
		t.Fatal(cleared.Errors)
	}
	rows = cleared.Data.(map[string]any)["accounts"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["description"] != nil || rows[0].(map[string]any)["firstName"] != nil || rows[0].(map[string]any)["lastName"] != nil {
		t.Fatal(rows)
	}
	for _, bad := range []string{"//example.org", "/~share/private", "/articles/~new", "/products/../events", "/users?token=1", "/articles/%2f", "/articles#secret", "/" + strings.Repeat("x", 512)} {
		if r := api.ExecuteOn(caller, tx, `mutation($path:String!){setLastPage(lastPage:$path)}`, "", map[string]any{"path": bad}); len(r.Errors) == 0 {
			t.Fatal("accepted invalid page", bad)
		}
	}
	for _, path := range []string{"/articles/1", "/articles/1", "/~permissions", "/~overview", "/products", ""} {
		r := api.ExecuteOn(caller, tx, `mutation($path:String!){setLastPage(lastPage:$path)}`, "", map[string]any{"path": path})
		if len(r.Errors) > 0 || r.Data.(map[string]any)["setLastPage"] != path {
			t.Fatal(r)
		}
		var saved string
		if err := tx.QueryRowContext(ctx, "SELECT last_page FROM app_accounts WHERE id='editor'").Scan(&saved); err != nil || saved != path {
			t.Fatal(saved, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE app_site_settings SET default_appearance='dark' WHERE tenant_id='A'"); err != nil {
		t.Fatal(err)
	}
	appearances := func() map[string]string {
		t.Helper()
		rows, err := tx.QueryContext(ctx, "SELECT id,ui_appearance FROM app_accounts")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		values := map[string]string{}
		for rows.Next() {
			var id, mode string
			if err := rows.Scan(&id, &mode); err != nil {
				t.Fatal(err)
			}
			values[id] = mode
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return values
	}
	want := appearances()
	for _, mode := range []string{"inherit", "light", "auto", "dark", "dark", "inherit"} {
		r := api.ExecuteOn(caller, tx, "mutation{setAccountAppearance(appearance:"+mode+")}", "", nil)
		if len(r.Errors) > 0 || r.Data.(map[string]any)["setAccountAppearance"] != mode {
			t.Fatal(r)
		}
		r = api.ExecuteOn(caller, tx, "{accountPreferences{appearance defaultAppearance}}", "", nil)
		if len(r.Errors) > 0 {
			t.Fatal(r.Errors)
		}
		pref := r.Data.(map[string]any)["accountPreferences"].(map[string]any)
		if pref["appearance"] != mode || pref["defaultAppearance"] != "dark" {
			t.Fatal(pref)
		}
		want["editor"] = mode
		if !maps.Equal(want, appearances()) {
			t.Fatal("unexpected change to account appearance", mode)
		}
	}
	// A revoked session must not read or update the preference.
	if _, err = tx.ExecContext(ctx, "UPDATE app_accounts SET status='suspended' WHERE id='editor'"); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{"{accountPreferences{language lastPage}}", `mutation{setLastPage(lastPage:"/articles")}`, "mutation{setAccountLanguage(language:enUS)}", "mutation{setAccountAppearance(appearance:light)}", "{accounts{title}}", `mutation{accounts(id:"editor",update:{location:"forbidden"}){id}}`} {
		r := api.ExecuteOn(caller, prefs, doc, "", nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != "session expired" || prefs.queries != 1 {
			t.Fatal(r, prefs.queries)
		}
	}
}

func TestRequiredPolicyScope(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE app_store(id INTEGER PRIMARY KEY); CREATE TABLE app_permissions(category_id INTEGER); INSERT INTO app_permissions VALUES(3)"); err != nil {
		t.Fatal(err)
	}
	if err := seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_permissions") {
		t.Fatal("missing policy scope", err)
	}
	var id int
	if err := db.QueryRow("SELECT category_id FROM app_permissions").Scan(&id); err != nil || id != 3 {
		t.Fatal(id, err)
	}
}

func TestRequiredPolicyBindings(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE app_store(id INTEGER PRIMARY KEY);
CREATE TABLE app_permissions(category_key TEXT, author_key TEXT);
CREATE TABLE app_role_policies(role_id INTEGER,policy_id INTEGER,PRIMARY KEY(role_id,policy_id));
CREATE TABLE app_account_policies(account_id TEXT,policy_id INTEGER,PRIMARY KEY(account_id,policy_id));
INSERT INTO app_role_policies VALUES(1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_account_policies.id") {
		t.Fatal(err)
	}
	for _, table := range []string{"app_role_policies", "app_account_policies"} {
		if _, err := db.Exec("ALTER TABLE " + table + " ADD COLUMN id TEXT; ALTER TABLE " + table + " ADD COLUMN sort SMALLINT"); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_access_rules") {
		t.Fatal(err)
	}
	var policy int
	if err := db.QueryRow("SELECT policy_id FROM app_role_policies WHERE role_id=1").Scan(&policy); err != nil || policy != 1 {
		t.Fatal(policy, err)
	}
}

func TestRequiredLanguageColumns(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = seed(db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE app_languages DROP COLUMN direction"); err != nil {
		t.Fatal(err)
	}
	if err = seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_languages.direction") {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE app_languages ADD COLUMN direction VARCHAR(4) NOT NULL DEFAULT 'auto' CHECK(direction IN ('auto','ltr','rtl'))"); err != nil {
		t.Fatal(err)
	}
	if err = seed(db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM app_languages WHERE direction='auto'").Scan(&n); err != nil || n != 8 {
		t.Fatal(err, n)
	}
	for _, column := range []string{"language_field", "language_direction_field"} {
		if _, err = db.Exec("ALTER TABLE app_translation_settings DROP COLUMN " + column); err != nil {
			t.Fatal(err)
		}
		if err = seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_translation_settings") {
			t.Fatal(column, err)
		}
		if _, err = db.Exec("ALTER TABLE app_translation_settings ADD COLUMN " + column + " VARCHAR(32)"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("ALTER TABLE app_languages DROP COLUMN position"); err != nil {
		t.Fatal(err)
	}
	if err = seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_languages.position") {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE app_languages ADD COLUMN position INT4"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE app_languages DROP COLUMN name"); err != nil {
		t.Fatal(err)
	}
	if err = seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_languages.name") {
		t.Fatal(err)
	}
	if _, err = db.Exec("ALTER TABLE app_languages ADD COLUMN name VARCHAR(120)"); err != nil {
		t.Fatal(err)
	}
	if err = seed(db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TABLE app_translation_settings"); err != nil {
		t.Fatal(err)
	}
	if err = seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_translation_settings") {
		t.Fatal(err)
	}
}

func TestUnexpectedCredentialTable(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE app_store(id INTEGER PRIMARY KEY);CREATE TABLE app_external_accounts(password_hash TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := seed(db, "sqlite"); err == nil || !strings.Contains(err.Error(), "app_external_accounts") {
		t.Fatal("unexpected credential table must block discovery", err)
	}
}

func TestRegistrationSeed(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	t.Setenv("CMS_REGISTER_ROLE", "admin")
	if seed(db, "sqlite") == nil {
		t.Fatal("accepted admin role")
	}
	for _, role := range []string{"publisher", "reader"} {
		t.Setenv("CMS_REGISTER_ROLE", role)
		if err := seed(db, "sqlite"); err != nil {
			t.Fatal(err)
		}
		var got string
		if err := db.QueryRow("SELECT default_role FROM app_registration_settings WHERE id=1").Scan(&got); err != nil || got != "publisher" {
			t.Fatal(err, got)
		}
	}
}

func TestRegistrationNoRole(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"", "reader"} {
		t.Setenv("CMS_REGISTER_ROLE", role)
		if err := seed(db, "sqlite"); err != nil {
			t.Fatal(err)
		}
		var id int
		if err := db.QueryRow("SELECT id FROM app_registration_settings WHERE default_role IS NULL").Scan(&id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRegistration(t *testing.T) {
	db, d := storageDB(t)
	ctx := t.Context()
	t.Setenv("CMS_ADMIN_TOKEN", rand.Text())

	t.Setenv("CMS_REGISTER_MODE", "")
	t.Setenv("CMS_REGISTER_URLS", "")
	t.Setenv("CMS_SMTP_PORT", "2525")
	build := func(sec security) *engine.Engine {
		t.Helper()
		e, err := engine.New(ctx, db, d, config(db, d, sec, nil))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	sec, err := newSecurity(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	info, err := build(sec).Introspect(ctx)
	if err != nil || strings.Contains(string(info), `"registerUser`) || strings.Contains(string(info), `"registrations"`) {
		t.Fatal("registration must be private by default", err)
	}
	for _, mode := range []string{"invalid", "verify"} {
		t.Setenv("CMS_REGISTER_MODE", mode)
		if _, err := newSecurity(":memory:"); err == nil {
			t.Fatal("invalid registration configuration", mode)
		}
	}
	for _, url := range []string{" ", "https://cms.example.invalid/ http://remote.invalid/", "http://example.invalid", "https://example.invalid/#", "https://example.invalid/?redirect=x", "https://name@example.invalid/"} {
		t.Setenv("CMS_REGISTER_URLS", url)
		if _, err := newSecurity(":memory:"); err == nil {
			t.Fatal("invalid registration URL accepted")
		}
	}
	const first = "https://cms.example.invalid/"
	const second = "https://register.example.invalid/"
	t.Setenv("CMS_REGISTER_URLS", first+" "+second)
	sec, err = newSecurity(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	api := build(sec)
	admin := context.WithValue(ctx, identity{}, session{id: "admin"})
	const save = `mutation($pattern:TextFilter!,$enabled:Int!){registrationSettings(id:1,update:{emailFilter:$pattern,enabled:$enabled}){enabled emailFilter}}`
	var original string
	var originalRole *string
	if err := db.QueryRow("SELECT email_filter,default_role FROM app_registration_settings WHERE id=1").Scan(&original, &originalRole); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("UPDATE app_registration_settings SET enabled=1,verify_email=1,email_filter="+d.Bind(1)+",default_role="+d.Bind(2)+" WHERE id=1", original, originalRole)
	setRole := func(role any, ok bool) {
		t.Helper()
		r := api.Execute(admin, `mutation($role:String){registrationSettings(id:1,update:{defaultRole:$role}){defaultRole}}`, "", map[string]any{"role": role})
		if (len(r.Errors) == 0) != ok {
			t.Fatal(role, r.Errors)
		}
	}
	setRole("admin", false)
	setRole(nil, true)
	var count int
	if err := db.QueryRow("SELECT count(*) FROM app_registration_settings WHERE default_role IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatal(err, count)
	}
	setRole("editor", true)
	for _, tc := range []struct {
		who     context.Context
		pattern map[string]any
		open    int
		ok      bool
	}{
		{ctx, map[string]any{}, 0, false}, {admin, map[string]any{"regex": "["}, 0, false}, {admin, map[string]any{}, 2, false}, {admin, map[string]any{}, 0, true},
	} {
		r := api.Execute(tc.who, save, "", map[string]any{"enabled": tc.open, "pattern": tc.pattern})
		if (len(r.Errors) == 0) != tc.ok {
			t.Fatal("registration settings", r.Errors)
		}
	}
	const email = "registration-boundary@example.invalid"
	defer db.Exec("DELETE FROM app_accounts WHERE email='" + email + "'")
	query := func(doc string, vars map[string]any, want bool) {
		t.Helper()
		result := api.Execute(ctx, doc, "", vars)
		if (len(result.Errors) == 0) != want {
			t.Fatal("unexpected registration result", doc)
		}
	}
	const start = `mutation($email:String!,$password:String!){registerUser(email:$email,password:$password)}`
	query(`{registrationSettings(id:1){enabled}}`, nil, true)
	query(`{registrationSettings(id:1){emailFilter}}`, nil, false)
	query(`{registrationSettings(id:1){defaultRole}}`, nil, false)
	query(start, map[string]any{"email": email, "password": rand.Text()}, false)
	if r := api.Execute(admin, save, "", map[string]any{"enabled": 1, "pattern": map[string]any{"and": []any{map[string]any{"regex": `[a-z-]+@example\.invalid`}, map[string]any{"not": map[string]any{"startsWith": "spam"}}}}}); len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	const custom = `mutation($email:String!,$password:String!,$link:String!,$first:String){registerUser(email:$email,password:$password,firstName:$first,lastName:" 李 ",verificationUrl:$link)}`
	for _, bad := range []string{"", first + "other", first + "?redirect=x", "https://cms.example.invalid.evil.invalid/"} {
		query(custom, map[string]any{"email": email, "password": rand.Text(), "link": bad}, false)
	}
	for _, bad := range []string{email + ".other", "1" + email, "a@exampleXinvalid", "spam@example.invalid"} {
		query(start, map[string]any{"email": bad, "password": rand.Text()}, false)
	}
	const activate = `mutation($code:String!){registerUserVerify(code:$code)}`
	query(`mutation($password:String!){registerUser(email:"rollback@example.invalid",password:$password) registerUserVerify(code:"invalid")}`, map[string]any{"password": rand.Text()}, false)
	var pending int
	if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE email='rollback@example.invalid'").Scan(&pending); err != nil || pending != 0 || len(sec.wake) != 0 {
		t.Fatal("rolled back registration notified worker", err)
	}
	const toggle = `mutation($v:Int!){registrationSettings(id:1,update:{verifyEmail:$v}){verifyEmail}}`
	query(toggle, map[string]any{"v": 0}, false)
	query(`{registrationSettings(id:1){enabled verifyEmail}}`, nil, true)
	setVerification := func(v int, want bool) {
		t.Helper()
		r := api.Execute(admin, toggle, "", map[string]any{"v": v})
		if (len(r.Errors) == 0) != want {
			t.Fatal(v, r.Errors)
		}
	}
	setVerification(2, false)
	var originalHash, originalID string
	for _, expired := range []bool{true, false} {
		pass := rand.Text()
		first := " 刚 "
		if !expired {
			first = "不覆盖"
		}
		query(custom, map[string]any{"email": " " + strings.ToUpper(email) + " ", "password": pass, "link": second, "first": first}, true)
		select {
		case <-sec.wake:
		default:
			t.Fatal("committed registration did not notify worker")
		}
		var sealed, key, hash, id string
		if err := db.QueryRow("SELECT delivery,digest,password_hash,a.id FROM app_accounts a JOIN app_sessions s ON s.account_id=a.id WHERE s.kind='register' AND a.status='unverified' AND email='"+email+"'").Scan(&sealed, &key, &hash, &id); err != nil {
			t.Fatal(err)
		}
		removed := sec
		removed.registerURLs = removed.registerURLs[:1]
		if _, _, err := removed.delivery("register", id, sealed); err == nil {
			t.Fatal("queued mail redirected after removal")
		}
		code, mail, err := sec.delivery("register", id, sealed)
		if mail.link != second {
			t.Fatal("registration destination changed")
		}
		if err != nil || digest(code) != key || code == sealed || hash == pass {
			t.Fatal("invalid pending registration")
		}
		vars := map[string]any{"code": code}
		if expired {
			originalHash, originalID = hash, id
			setRole("publisher", true)
			if _, err := db.Exec("UPDATE app_sessions SET expires=0 WHERE account_id='" + id + "'"); err != nil {
				t.Fatal(err)
			}
			query(activate, vars, false)
			continue
		}
		if originalHash != hash || originalID != id {
			t.Fatal("registration resend replaced identity or password")
		}
		var codes int
		if err := db.QueryRow("SELECT count(*) FROM app_sessions WHERE kind='register' AND account_id='" + id + "'").Scan(&codes); err != nil || codes != 1 {
			t.Fatal("previous code survived resend", err)
		}
		query(`mutation($code:String!){a:registerUserVerify(code:$code) b:registerUserVerify(code:$code)}`, vars, false)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE email='" + email + "' AND status='unverified'").Scan(&n); err != nil || n != 1 {
			t.Fatal("verification escaped rollback", err)
		}
		setVerification(0, true)
		query(custom, map[string]any{"email": email, "password": rand.Text(), "link": first}, false)
		query(activate, vars, true)
		query(activate, vars, false)
		setVerification(1, true)
		if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE email='" + email + "' AND role='editor' AND tenant_id='A' AND status='active' AND first_name='刚' AND last_name='李' AND name='李 刚'").Scan(&n); err != nil || n != 1 {
			t.Fatal("incorrect registration scope", err)
		}
	}
	setRole("editor", true)
	const blocked = "registration-blocked@example.invalid"
	defer db.Exec("DELETE FROM app_accounts WHERE email='" + blocked + "'")
	query(start, map[string]any{"email": blocked, "password": rand.Text()}, true)
	var id, data string
	if err := db.QueryRow("SELECT a.id,s.delivery FROM app_accounts a JOIN app_sessions s ON s.account_id=a.id WHERE a.email='"+blocked+"' AND s.kind='register'").Scan(&id, &data); err != nil {
		t.Fatal(err)
	}
	code, mail, err := sec.delivery("register", id, data)
	if mail.link != first {
		t.Fatal("incorrect default registration destination")
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"suspended", "unverified"} {
		if _, err := db.Exec("UPDATE app_accounts SET status='" + status + "' WHERE id='" + id + "'"); err != nil {
			t.Fatal(err)
		}
	}
	query(activate, map[string]any{"code": code}, false)
	if err := db.QueryRow("SELECT count(*) FROM app_sessions WHERE account_id='" + id + "'").Scan(&pending); err != nil || pending != 0 {
		t.Fatal("revoked registration code survived status change", err)
	}
	t.Setenv("CMS_REGISTER_MODE", "direct")
	if _, err := newSecurity(":memory:"); err == nil {
		t.Fatal("verification URLs accepted for direct registration")
	}
	t.Setenv("CMS_REGISTER_URLS", "")
	t.Setenv("CMS_SMTP_PORT", "")
	t.Setenv("CMS_INVITE_URLS", "")
	t.Setenv("CMS_ADMIN_TOKEN", "")
	if _, err := newSecurity(":memory:"); err == nil {
		t.Fatal("registration opened without account administration")
	}
	t.Setenv("CMS_ADMIN_TOKEN", rand.Text())
	setRole("reader", true)
	sec, err = newSecurity(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	api = build(sec)
	info, err = api.Introspect(ctx)
	if err != nil || strings.Contains(string(info), `"registerUserVerify"`) || strings.Contains(string(info), `"verifyEmail"`) || strings.Contains(string(info), `"verificationUrl"`) {
		t.Fatal("verification exposed in direct mode", err)
	}
	const direct = "registration-direct@example.invalid"
	defer db.Exec("DELETE FROM app_accounts WHERE email='" + direct + "'")
	query(custom, map[string]any{"email": direct, "password": rand.Text(), "link": first}, false)
	query(start, map[string]any{"email": direct + ".other", "password": rand.Text()}, false)
	query(start, map[string]any{"email": blocked, "password": rand.Text()}, true)
	if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE id='" + id + "' AND status='unverified' AND role='editor'").Scan(&pending); err != nil || pending != 1 {
		t.Fatal("direct registration activated existing account", err)
	}
	query(`mutation($pass:String!){a:registerUser(email:"registration-direct@example.invalid",password:$pass) b:registerUser(email:"bad",password:$pass)}`, map[string]any{"pass": rand.Text()}, false)
	if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE email='" + direct + "'").Scan(&pending); err != nil || pending != 0 {
		t.Fatal("direct registration escaped rollback", err)
	}
	query(start, map[string]any{"email": direct, "password": rand.Text()}, true)
	if err := db.QueryRow("SELECT count(*) FROM app_accounts a LEFT JOIN app_sessions s ON s.account_id=a.id WHERE a.email='" + direct + "' AND a.status='active' AND a.role='reader' AND a.tenant_id='A' AND s.digest IS NULL").Scan(&pending); err != nil || pending != 1 || len(sec.wake) != 0 {
		t.Fatal("unexpected direct account or verification", err)
	}

}

func TestInvitation(t *testing.T) {
	db, d := storageDB(t)
	ctx := t.Context()
	t.Setenv("CMS_ADMIN_TOKEN", rand.Text())
	t.Setenv("CMS_REGISTER_MODE", "")
	t.Setenv("CMS_REGISTER_URLS", "")
	t.Setenv("CMS_INVITE_URLS", "")
	t.Setenv("CMS_SMTP_PORT", "2525")
	var reads, writes int
	build := func() (security, *engine.Engine) {
		t.Helper()
		sec, err := newSecurity(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		cfg := config(db, d, sec, nil)
		if action, ok := cfg.Actions["inviteUser"]; ok {
			run := action.Run
			action.Run = func(ctx context.Context, r engine.Runner, g engine.Grant, a map[string]any) (any, error) {
				c := &queryCounter{Runner: r, match: []string{""}}
				result, err := run(ctx, c, g, a)
				reads, writes = c.queries, c.writes
				return result, err
			}
			cfg.Actions["inviteUser"] = action
		}
		api, err := engine.New(ctx, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return sec, api
	}
	_, disabled := build()
	info, err := disabled.Introspect(ctx)
	if err != nil || strings.Contains(string(info), `"inviteUser"`) || strings.Contains(string(info), `"acceptInvite"`) || !strings.Contains(string(info), `"login"`) {
		t.Fatal("incorrect disabled schema", err)
	}
	const link = "https://cms.example.invalid/app/"
	for _, bad := range []string{" ", link + " http://remote.invalid/", link + "?x", link + "#", "https://user@remote.invalid/"} {
		t.Setenv("CMS_INVITE_URLS", bad)
		if _, err := newSecurity(":memory:"); err == nil {
			t.Fatal("invalid invite URL accepted")
		}
	}
	t.Setenv("CMS_INVITE_URLS", "http://localhost/ "+link)
	t.Setenv("CMS_SMTP_PORT", "")
	if _, err := newSecurity(":memory:"); err == nil {
		t.Fatal("invites without mail")
	}
	t.Setenv("CMS_SMTP_PORT", "2525")
	sec, api := build()
	admin := context.WithValue(ctx, identity{}, session{id: "admin"})
	const email = "invite-boundary@example.invalid"
	defer db.Exec("DELETE FROM app_accounts WHERE email='" + email + "'")
	const field = `inviteUser(email:"Invite-Boundary@example.invalid",role:"reader",subject:"加入工作台",inviteUrl:"` + link + `")`
	const doc = "mutation{" + field + "}"
	run := func(c context.Context, q string, v map[string]any, ok bool) {
		t.Helper()
		result := api.Execute(c, q, "", v)
		if (len(result.Errors) == 0) != ok {
			t.Fatal("unexpected invitation result", q)
		}
	}
	run(ctx, doc, nil, false)
	run(context.WithValue(ctx, identity{}, session{id: "editor"}), doc, nil, false)
	run(admin, strings.Replace(doc, "reader", "admin", 1), nil, false)
	run(admin, strings.Replace(doc, link, link+"other", 1), nil, false)
	for _, bad := range []string{"x\r\nBcc: invalid", strings.Repeat("邀", 121), "a\x00b"} {
		run(admin, `mutation($subject:String!){inviteUser(email:"invite-boundary@example.invalid",role:"reader",subject:$subject)}`, map[string]any{"subject": bad}, false)
	}
	run(admin, "mutation{a:"+field+" b:"+strings.Replace(field, "reader", "admin", 1)+"}", nil, false)
	const batch = `mutation($emails:[String!]!){inviteUser(email:$emails,role:"editor")}`
	for _, emails := range [][]any{{}, make([]any, 101), {"broken", email}} {
		if len(emails) > 100 {
			for i := range emails {
				emails[i] = email
			}
		}
		run(admin, batch, map[string]any{"emails": emails}, false)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE email='" + email + "'").Scan(&count); err != nil || count != 0 || len(sec.wake) != 0 {
		t.Fatal("rolled back invite escaped", err)
	}
	emails := make([]any, 100)
	for i := range emails {
		emails[i] = "batch" + strconv.Itoa(i) + "@invite-batch.invalid"
	}
	defer db.Exec("DELETE FROM app_accounts WHERE email LIKE '%@invite-batch.invalid'")
	for _, want := range []int{2, 3} {
		run(admin, batch, map[string]any{"emails": emails}, true)
		if reads != 1 || writes != want {
			t.Fatal("unexpected batch SQL count", reads, writes)
		}
		var accounts int
		if err := db.QueryRow("SELECT count(DISTINCT a.id),count(*) FROM app_accounts a JOIN app_sessions s ON a.id=s.account_id WHERE a.email LIKE '%@invite-batch.invalid' AND a.status='invited' AND s.kind='invite'").Scan(&accounts, &count); err != nil || accounts != 100 || count != 100 {
			t.Fatal("incomplete batch", err)
		}
	}
	<-sec.wake
	run(admin, doc, nil, true)
	var id, name, tenant, payload, hash string
	var expires int64
	if err := db.QueryRow("SELECT a.id,a.name,a.tenant_id,s.delivery,s.digest,s.expires FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE s.kind='invite' AND a.email='"+email+"'").Scan(&id, &name, &tenant, &payload, &hash, &expires); err != nil {
		t.Fatal(err)
	}
	token, dest, err := sec.delivery("invite", id, payload)
	if err != nil || dest.link != link || dest.subject != "加入工作台" || strings.Contains(payload, dest.subject) || name != "invite-boundary" || tenant != "A" || digest(token) != hash || strings.Contains(payload, token) || len(sec.wake) != 1 || expires < time.Now().Add(11*time.Hour).Unix() {
		t.Fatal("invalid queued invitation")
	}
	sec.inviteURLs = sec.inviteURLs[:1]
	if _, _, err := sec.delivery("invite", id, payload); err == nil {
		t.Fatal("redirected pending mail")
	}
	const accept = `mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}`
	vars := map[string]any{"code": token, "password": rand.Text()}
	run(ctx, strings.Replace(accept, "}", ` b:acceptInvite(code:"invalid",password:$password)}`, 1), vars, false)
	update := func(exp int64) {
		t.Helper()
		if _, err := db.Exec("UPDATE app_sessions SET expires="+d.Bind(1)+" WHERE account_id="+d.Bind(2), exp, id); err != nil {
			t.Fatal(err)
		}
	}
	update(0)
	run(ctx, accept, vars, false)
	const second = "invite-second@example.invalid"
	defer db.Exec("DELETE FROM app_accounts WHERE email='" + second + "'")
	run(admin, batch, map[string]any{"emails": []any{email, second, strings.ToUpper(second)}}, true)
	var status, role string
	if err := db.QueryRow("SELECT a.status,a.role,s.delivery FROM app_accounts a JOIN app_sessions s ON a.id=s.account_id WHERE a.id="+d.Bind(1), id).Scan(&status, &role, &payload); err != nil || status != "invited" || role != "editor" {
		t.Fatal("resend did not update pending account", err)
	}
	if err := db.QueryRow("SELECT count(*) FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE a.email IN ('" + email + "','" + second + "') AND s.kind='invite'").Scan(&count); err != nil || count != 2 {
		t.Fatal("duplicate invitations", count, err)
	}
	run(ctx, accept, vars, false)
	replacement, _, err := sec.delivery("invite", id, payload)
	if err != nil || replacement == token {
		t.Fatal("failed to rotate invitation")
	}
	vars["code"] = replacement
	run(ctx, accept, vars, true)
	if _, err := db.Exec("UPDATE app_accounts SET status='suspended' WHERE email='" + second + "'"); err != nil {
		t.Fatal(err)
	}
	<-sec.wake
	run(admin, `mutation{inviteUser(email:["`+email+`","`+second+`"],role:"publisher")}`, nil, true)
	if err := db.QueryRow("SELECT count(*) FROM app_accounts WHERE role='editor' AND ((email='" + email + "' AND status='active') OR (email='" + second + "' AND status='suspended'))").Scan(&count); err != nil || count != 2 || len(sec.wake) != 0 {
		t.Fatal("resend changed a non-pending account", err)
	}
	if _, err := db.Exec("UPDATE app_accounts SET tenant_id='B',status='invited' WHERE email='" + second + "'"); err != nil {
		t.Fatal(err)
	}
	run(admin, `mutation{inviteUser(email:"`+second+`",role:"publisher")}`, nil, true)
	if err := db.QueryRow("SELECT role FROM app_accounts WHERE email='" + second + "'").Scan(&role); err != nil || role != "editor" || len(sec.wake) != 0 {
		t.Fatal("foreign pending invite touched", err)
	}
	run(ctx, accept, vars, false)
	if err := db.QueryRow("SELECT count(*) FROM app_sessions WHERE account_id="+d.Bind(1), id).Scan(&count); err != nil || count != 0 {
		t.Fatal("activation started a session", err)
	}
}

func policyFixture(t testing.TB) (*sql.Tx, *engine.Engine, func(string, string, bool)) {
	t.Helper()
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{registration: true}, nil))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	run := func(actor, doc string, ok bool) {
		t.Helper()
		ctx := context.WithValue(t.Context(), identity{}, session{id: actor})
		if _, err := tx.Exec("SAVEPOINT role_step"); err != nil {
			t.Fatal(err)
		}
		res := api.ExecuteOn(ctx, tx, doc, "", nil)
		if (len(res.Errors) == 0) != ok {
			t.Fatal(doc, res.Errors)
		}
		if !ok {
			if _, err := tx.Exec("ROLLBACK TO SAVEPOINT role_step"); err != nil {
				t.Fatal(err)
			}
		}
	}
	return tx, api, run
}

func TestRoleHierarchy(t *testing.T) {
	tx, _, run := policyFixture(t)
	run("admin", `mutation{roles(insert:[{id:801,name:"Studio",parentId:2},{id:802,name:"Design",parentId:801}]){id name}}`, true)
	run("admin", `mutation{accounts(id:"reader",update:{role:"Design"}){role}}`, true)
	run("reader", `{roles{id}}`, false)
	run("reader", `mutation{products(id:1,update:{stock:97}){id}}`, true)
	run("admin", `mutation{restrictions(insert:{role:"Studio",collection:"products",operation:"update",fieldName:"stock"}){id}}`, true)
	run("reader", `mutation{products(id:1,update:{stock:98}){id}}`, false)
	run("admin", `mutation{moveRoles(items:[{id:801,previous:2}],parent:802)}`, false)
	run("admin", `mutation{moveRoles(items:[{id:801,previous:2}],parent:4)}`, false)
	run("admin", `mutation{roles(id:801,update:{parentId:802}){id}}`, false)
	run("admin", `mutation{roles(id:801,delete:true){id}}`, false)
	run("admin", `mutation{moveRoles(items:[{id:801,previous:2}],parent:1)}`, true)
	run("reader", `mutation{products(id:1,update:{price:3}){id}}`, false)
	for _, doc := range []string{`mutation{roles(insert:{name:"admin",parentId:2}){id}}`, `mutation{roles(insert:{name:"orphan"}){id}}`, `mutation{moveRoles(items:[{id:1}],parent:2)}`, `mutation{accounts(id:"reader",update:{role:"unknown"}){id}}`} {
		run("admin", doc, false)
	}
	run("admin", `mutation{roles(insert:{name:"　Studio",parentId:1}){id}}`, false)
	run("admin", `mutation{roles(insert:{name:"Studio\nTeam",parentId:1}){id}}`, false)
	run("admin", `mutation{roles(upsert:{id:801,name:"Studio",parentId:802}){id}}`, false)
	run("admin", `mutation{registrationSettings(id:1,update:{defaultRole:"Studio"}){defaultRole}}`, true)
	run("admin", `mutation{moveRoles(items:[{id:801,previous:1}],parent:3)}`, true)
	if _, err := tx.Exec("INSERT INTO app_shares(id,tenant_id,owner_id,name,starts,ends,use_limit,product_id) VALUES ('inherited','A','reader','Sample',0,0,0,1)"); err != nil {
		t.Fatal(err)
	}
	checkShare := func(want int) {
		t.Helper()
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM app_shares WHERE id='inherited' AND " + ownerActive).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	checkShare(1)
	run("admin", `mutation{restrictions(insert:{role:"Studio",collection:"products",operation:"access",fieldName:"price"}){id}}`, true)
	checkShare(0)
	run("admin", `mutation{restrictions(where:{role:{eq:"Studio"},operation:{eq:"access"}},delete:true){id}}`, true)
	checkShare(1)
	run("admin", `mutation{moveRoles(items:[{id:801,previous:3}],parent:1)}`, true)
	checkShare(0)
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM app_accounts a JOIN app_roles c ON a.role=c.name AND a.tenant_id=c.tenant_id JOIN app_roles p ON p.id=c.parent_id JOIN app_products q ON q.id=1 WHERE a.id='reader' AND p.parent_id=1 AND q.stock=97").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func policyAccessRules(t *testing.T) {
	tx, api, run := policyFixture(t)
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO app_policies(id,tenant_id,name) VALUES(859,'A','Rule fixture')")
	exec("INSERT INTO app_role_policies(id,role_id,policy_id,tenant_id) VALUES('00000000-0000-4000-8000-000000000001',1,859,'A')")
	exec("INSERT INTO app_account_policies(id,account_id,policy_id,tenant_id) VALUES('00000000-0000-4000-8000-000000000001','reader',859,'A')")
	const remove = `mutation{deleteAccessRules(ids:["00000000-0000-4000-8000-000000000001","00000000-0000-4000-8000-000000000002"])}`
	run("admin", remove, false)
	exec("UPDATE app_account_policies SET id='00000000-0000-4000-8000-000000000002' WHERE policy_id=859")
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	counter := &queryCounter{Runner: tx, match: []string{"app_access_rules"}}
	res := api.ExecuteOn(ctx, counter, `{accessRules(limit:2,orderBy:{id:asc}){id accountId roleId}}`, "", nil)
	if len(res.Errors) > 0 || counter.queries != 1 || counter.writes != 0 {
		t.Fatal(res.Errors, counter)
	}
	// Count the base tables independently of the view, including a public
	// binding. Neither the page offset nor its limit may affect either count.
	exec("INSERT INTO app_public_policies(id,policy_id,tenant_id) VALUES('00000000-0000-4000-8000-000000000003',859,'A')")
	const page = `query($filter:AccessRulesWhere!){
		all:accessRules{countRows}
		matched:accessRules(where:$filter){countRows}
		page:accessRules(where:$filter,orderBy:{id:asc},offset:1,limit:1){id ownerKind}
	}`
	var total, matched string
	if err := tx.QueryRow(`SELECT count(*),count(CASE WHEN p.name LIKE '%fixture%' THEN 1 END)
 FROM (SELECT tenant_id,policy_id FROM app_role_policies UNION ALL SELECT tenant_id,policy_id FROM app_account_policies UNION ALL SELECT tenant_id,policy_id FROM app_public_policies) b
 JOIN app_policies p ON p.tenant_id=b.tenant_id AND p.id=b.policy_id WHERE b.tenant_id='A'`).Scan(&total, &matched); err != nil {
		t.Fatal(err)
	}
	counter.queries = 0
	res = api.ExecuteOn(ctx, counter, page, "", map[string]any{"filter": map[string]any{"policyName": map[string]any{"contains": "fixture"}}})
	if len(res.Errors) > 0 || counter.queries != 1 || counter.writes != 0 {
		t.Fatal(res.Errors, counter)
	}
	data := res.Data.(map[string]any)
	first := func(key string) map[string]any {
		t.Helper()
		rows := data[key].([]any)
		if len(rows) != 1 {
			t.Fatal(data)
		}
		return rows[0].(map[string]any)
	}
	if matched != "3" || first("all")["countRows"] != total || first("matched")["countRows"] != matched || first("page")["ownerKind"] != "account" {
		t.Fatal(data, total, matched)
	}
	// Different patches share a single action. A single search term
	// matches one rule by sort and another by its policy's public name.
	exec("INSERT INTO app_policies(id,tenant_id,name) VALUES(860,'A','Published 196358')")
	run("admin", `mutation{
		updateAccessRules(changes:[
 {id:"00000000-0000-4000-8000-000000000001",patch:{sort:196358}},
 {id:"00000000-0000-4000-8000-000000000002",patch:{sort:-5,policyId:860}}
 ]){id sort policy{name}}
 }`, true)
	var roleSort, accountSort int
	if err := tx.QueryRow(`SELECT r.sort,a.sort FROM app_role_policies r CROSS JOIN app_account_policies a
 WHERE r.policy_id=859 AND a.policy_id=860 AND r.tenant_id='A' AND a.tenant_id='A'`).Scan(&roleSort, &accountSort); err != nil || roleSort != 196358 || accountSort != -5 {
		t.Fatal(err, roleSort, accountSort)
	}
	counter.queries = 0
	res = api.ExecuteOn(ctx, counter, `query($q:String!){
        all:accessRules{countRows}
        matched:accessRules(search:$q){countRows}
        page:accessRules(search:$q,orderBy:{id:asc},offset:1,limit:1){id ownerKind}
    }`, "", map[string]any{"q": "196358"})
	if len(res.Errors) > 0 || counter.queries != 1 || counter.writes != 0 {
		t.Fatal(res.Errors, counter)
	}
	data = res.Data.(map[string]any)
	if first("all")["countRows"] != total || first("matched")["countRows"] != "2" || first("page")["ownerKind"] != "account" {
		t.Fatal(data)
	}
	run("admin", remove, true)
	var left int
	if err := tx.QueryRow("SELECT (SELECT count(*) FROM app_role_policies WHERE policy_id=859)+(SELECT count(*) FROM app_account_policies WHERE policy_id IN (859,860))").Scan(&left); err != nil || left != 0 {
		t.Fatal(err, left)
	}
}

func ruleBatchFixture(t testing.TB) (*sql.Tx, *engine.Engine, func(string, string, bool)) {
	t.Helper()
	tx, api, run := policyFixture(t)
	values := make([]string, 401)
	for i := range values {
		values[i] = fmt.Sprintf("(%d,'A','Ordered batch %d')", 35001+i, i)
	}
	for _, stmt := range []string{
		"INSERT INTO app_policies(id,tenant_id,name) VALUES " + strings.Join(values, ","),
		"INSERT INTO app_role_policies(tenant_id,role_id,policy_id,sort) SELECT tenant_id,1,id,id FROM app_policies WHERE tenant_id='A' AND id BETWEEN 35001 AND 35401",
	} {
		if _, err := tx.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	return tx, api, run
}

func policyRuleBatches(t *testing.T) {
	tx, api, run := ruleBatchFixture(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	const scope = "tenant_id='A' AND policy_id BETWEEN 35001 AND 35401"
	read := func() []string {
		t.Helper()
		rows, err := tx.Query("SELECT id FROM app_role_policies WHERE " + scope + " AND sort>0 ORDER BY sort DESC")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return ids
	}
	want := read()
	if len(want) != 401 {
		t.Fatal(len(want))
	}
	const filter = `search:"Ordered batch",where:{sort:{gt:0}},orderBy:{sort:desc}`
	run("admin", `mutation{updateAccessRules(`+filter+`,expectedCount:400,patch:{sort:-1}){id}}`, false)
	for _, step := range []struct {
		args string
		keys []string
	}{
		{",offset:1,limit:399", want[1:400]},
		{",expectedCount:2", []string{want[0], want[400]}},
	} {
		result := api.ExecuteOn(ctx, tx, `mutation{updateAccessRules(`+filter+step.args+`,patch:{sort:-1}){id}}`, "", nil)
		if len(result.Errors) > 0 {
			t.Fatal(step.args, result.Errors)
		}
		rows := result.Data.(map[string]any)["updateAccessRules"].([]any)
		if len(rows) != len(step.keys) {
			t.Fatal(len(rows))
		}
		for i, row := range rows {
			if row.(map[string]any)["id"] != step.keys[i] {
				t.Fatal(i, row)
			}
		}
	}
	if remaining := read(); len(remaining) != 0 {
		t.Fatal(len(remaining))
	}
	run("admin", `mutation{deleteAccessRules(search:"Ordered batch",expectedCount:401)}`, true)
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM app_role_policies WHERE " + scope).Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
}

func policyRuleWrites(t *testing.T) {
	db, d := storageDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO app_policies(id,tenant_id,name) VALUES(859,'A','Rule fixture')"); err != nil {
		t.Fatal(err)
	}
	cfg := engine.Config{Actions: map[string]engine.Action{}}
	registerRuleActions(&cfg, d)
	check := func(op string, args map[string]any, reads, writes int) []any {
		t.Helper()
		counter := &queryCounter{Runner: tx, match: []string{"app_role_policies", "app_account_policies", "app_public_policies"}}
		action := cfg.Actions[op+"AccessRules"]
		var result []any
		var err error
		if action.Rows != nil {
			result, err = action.Rows(t.Context(), counter, engine.Grant{Tenant: "A"}, args)
		} else {
			_, err = action.Run(t.Context(), counter, engine.Grant{Tenant: "A"}, args)
		}
		if err != nil || counter.queries != reads || counter.writes != writes {
			t.Fatal(op, err, counter.queries, counter.writes)
		}
		return result
	}
	items := []any{map[string]any{"roleId": "1", "policyId": "859"}, map[string]any{"roleId": "2", "policyId": "859"}, map[string]any{"accountId": "reader", "policyId": "859"}}
	items = append(items, map[string]any{"accountId": nil, "roleId": nil, "policyId": "859"})
	keys := check("create", map[string]any{"items": items}, 0, 3)
	changes := make([]any, len(keys))
	for i, id := range keys {
		changes[i] = map[string]any{"id": id, "patch": map[string]any{"sort": i + 7}}
	}
	args := map[string]any{"changes": changes}
	check("update", args, 3, 3)
	check("update", args, 3, 0)
	for i, id := range keys {
		var sort int
		if err := tx.QueryRow("SELECT sort FROM app_access_rules WHERE id="+d.Bind(1), id).Scan(&sort); err != nil || sort != i+7 {
			t.Fatal(err, id, sort)
		}
	}
	check("delete", map[string]any{"ids": keys}, 3, 3)

	// A full batch in one source still needs only one UPDATE. Check both
	// the shared-value path and per-key assignments including explicit null.
	items = policyBatchInputs(t, tx)
	keys = check("create", map[string]any{"items": items}, 0, 1)
	changes = make([]any, len(keys))
	for i, id := range keys {
		changes[i] = map[string]any{"id": id, "patch": map[string]any{"sort": -1}}
	}
	args["changes"] = changes
	check("update", args, 3, 1)
	for i, change := range changes {
		var sort any
		if i%2 == 0 {
			sort = i
		}
		change.(map[string]any)["patch"] = map[string]any{"sort": sort}
	}
	check("update", args, 3, 1)
	check("update", args, 3, 0)
	var matched int
	if err := tx.QueryRow(`SELECT count(*) FROM app_role_policies WHERE tenant_id='A' AND role_id=1 AND policy_id BETWEEN -12199 AND -12000
 AND ((policy_id % 2 = 0 AND sort=-12000-policy_id) OR (policy_id % 2 <> 0 AND sort IS NULL))`).Scan(&matched); err != nil || matched != len(keys) {
		t.Fatal(err, matched)
	}
}

func policyBatchInputs(t testing.TB, tx *sql.Tx) []any {
	t.Helper()
	policies := make([]string, 200)
	items := make([]any, len(policies))
	for i := range policies {
		id := strconv.Itoa(-12000 - i)
		policies[i] = "(" + id + ",'A','Batch " + id + "')"
		items[i] = map[string]any{"roleId": "1", "policyId": id}
	}
	if _, err := tx.Exec("INSERT INTO app_policies(id,tenant_id,name) VALUES " + strings.Join(policies, ",")); err != nil {
		t.Fatal(err)
	}
	return items
}

// Compare the same 401 writes and key order with and without client paging.
// Sorting by the stable primary key makes the paged control equivalent.
func BenchmarkRuleSelection(b *testing.B) {
	for _, size := range []int{200, 401} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			tx, api, _ := ruleBatchFixture(b)
			ctx := context.WithValue(b.Context(), identity{}, session{id: "admin"})
			var docs []string
			for offset := 0; offset < 401; offset += size {
				page := ""
				if size < 401 {
					page = fmt.Sprintf("limit:%d,offset:%d,", size, offset)
				}
				docs = append(docs, fmt.Sprintf(`mutation($sort:Int!){updateAccessRules(search:"Ordered batch",%sexpectedCount:%d,patch:{sort:$sort},returnRows:false){id}}`, page, min(size, 401-offset)))
			}
			vars := map[string]any{"sort": 0}
			sort := 0
			b.ReportAllocs()
			for b.Loop() {
				sort = 1 - sort
				vars["sort"] = sort
				for _, doc := range docs {
					if res := api.ExecuteOn(ctx, tx, doc, "", vars); len(res.Errors) != 0 {
						b.Fatal(res.Errors)
					}
				}
			}
			var count int
			if err := tx.QueryRow(fmt.Sprintf("SELECT count(*) FROM app_role_policies WHERE tenant_id='A' AND policy_id BETWEEN 35001 AND 35401 AND sort=%d", sort)).Scan(&count); err != nil || count != 401 {
				b.Fatal(err, count)
			}
		})
	}
}

func BenchmarkRuleChanges(b *testing.B) {
	for _, size := range []int{1, 200} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			db, d := storageDB(b)
			ctx := b.Context()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			cfg := engine.Config{Actions: map[string]engine.Action{}}
			registerRuleActions(&cfg, d)
			grant := engine.Grant{Tenant: "A"}
			keys, err := cfg.Actions["createAccessRules"].Rows(ctx, tx, grant, map[string]any{"items": policyBatchInputs(b, tx)})
			if err != nil {
				b.Fatal(err)
			}
			update := cfg.Actions["updateAccessRules"].Rows
			counter := &queryCounter{Runner: tx, match: []string{""}}
			var batches [2][]map[string]any
			for pass := range batches {
				changes := make([]any, len(keys))
				for i, id := range keys {
					changes[i] = map[string]any{"id": id, "patch": map[string]any{"sort": pass*len(keys) + i}}
					if (i+1)%size == 0 {
						batches[pass] = append(batches[pass], map[string]any{"changes": changes[i+1-size : i+1]})
					}
				}
			}
			pass := 0
			for b.Loop() {
				for _, args := range batches[pass] {
					if _, err := update(ctx, counter, grant, args); err != nil {
						b.Fatal(err)
					}
				}
				pass = 1 - pass
			}
			b.ReportMetric(float64(counter.queries+counter.writes)/float64(b.N), "SQL/op")
		})
	}
}

func policyRuleRace(t *testing.T) {
	db, d := storageDB(t)
	api, err := engine.New(t.Context(), db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO app_policies(id,tenant_id,name) VALUES(859,'A','Before move'),(860,'A','After replace')"); err != nil {
		t.Fatal(err)
	}
	const cleanup = "DELETE FROM app_policies WHERE tenant_id='A' AND id IN (859,860)"
	defer func() {
		if _, err := db.Exec(cleanup); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, session{id: "admin"}), 15*time.Second)
	defer cancel()
	const id = "00000000-0000-4000-8000-000000000859"
	const move = `mutation{updateAccessRules(changes:[{id:"` + id + `",patch:{roleId:2},expected:{accountId:"reader",policyId:859}}]){id}}`
	const revoke = `mutation{deleteAccessRules(ids:["` + id + `"])}`
	const replace = `mutation{setAccountPolicies(changes:[{id:"reader",ids:[860],expectedIds:[859]}])}`
	const moveMatching = `mutation{updateAccessRules(search:"Before move",expectedCount:1,patch:{roleId:2}){id}}`
	const revokeMatching = `mutation{deleteAccessRules(search:"Before move",expectedCount:1)}`
	for _, operations := range [][]string{{move, revoke}, {move, replace}, {move, revoke, replace}, {moveMatching, revokeMatching}, {moveMatching, replace}, {moveMatching, revokeMatching, replace}} {
		if _, err := db.Exec("INSERT INTO app_account_policies(id,tenant_id,account_id,policy_id) VALUES('" + id + "','A','reader',859)"); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		run := func(doc string) <-chan bool {
			done := make(chan bool, 1)
			go func() {
				<-start
				done <- len(api.Execute(ctx, doc, "", nil).Errors) == 0
			}()
			return done
		}
		results := make(map[string]<-chan bool, len(operations))
		for _, op := range operations {
			results[op] = run(op)
		}
		close(start)
		ok := map[string]bool{}
		for op, result := range results {
			ok[op] = <-result
		}
		moved, revoked := ok[move] || ok[moveMatching], ok[revoke] || ok[revokeMatching]
		var total, roles, replaced int
		const verify = `SELECT count(*),
 count(CASE WHEN role_id=2 AND id='` + id + `' AND policy_id=859 THEN 1 END),
 count(CASE WHEN account_id='reader' AND policy_id=860 AND id<>'` + id + `' THEN 1 END)
 FROM app_access_rules WHERE policy_id IN (859,860)`
		if err := db.QueryRow(verify).Scan(&total, &roles, &replaced); err != nil {
			t.Fatal(err)
		}
		switch {
		case ok[replace] && !moved && !revoked && total == 1 && replaced == 1:
		case !ok[replace] && revoked && total == 0:
		case !ok[replace] && !revoked && moved && total == 1 && roles == 1:
		default:
			t.Fatal(ok, total, roles, replaced)
		}
		for _, q := range []string{"DELETE FROM app_role_policies WHERE policy_id=859", "DELETE FROM app_account_policies WHERE policy_id=860"} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func policyPublic(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
		policies(insert:[{id:859,name:"Guest"},{id:860,name:"Direct"}]){id}
		permissions(insert:[
		{policy:{connect:859},collection:"products",operation:"read",fieldName:"name"},
		{policy:{connect:860},collection:"products",operation:"read",fieldName:"stock"}
		]){id}
		accounts(id:"reader",update:{role:null}){id}
		setAccountPolicies(changes:[{id:"reader",ids:[860],expectedIds:[]}])
		createAccessRules(items:{policyId:859,roleId:null,accountId:null}){id policy{name}}
	}`, true)
	const both = `{products{id name stock}}`
	run("", `{products{id name}}`, true)
	run("", both, false)
	run("", `mutation{products(insert:{name:"Public",price:1}){id}}`, false)
	run("admin", `mutation{
 permissions(insert:[
  {policy:{connect:859},collection:"products",operation:"create",fieldName:"name"},
  {policy:{connect:859},collection:"products",operation:"create",fieldName:"price"},
  {policy:{connect:859},collection:"products",operation:"create",fieldName:"stock"},
  {policy:{connect:859},collection:"products",operation:"delete",fieldName:"*"}
 ]){id}
 fieldDefaults(insert:{policy:{connect:859},collection:"products",fieldName:"stock",integerValue:9}){id}
 validations(insert:{policy:{connect:859},collection:"products",operation:"create",fieldName:"name",rule:"maximum",threshold:8}){id}
}`, true)
	run("", `mutation{products(insert:{name:"Too long for this field",price:1}){id}}`, false)
	run("", `mutation{products(insert:{name:"Public",price:1}){id}}`, true)
	var n int
	if err := tx.QueryRow("SELECT stock FROM app_products WHERE name='Public' AND tenant_id='A'").Scan(&n); err != nil || n != 9 {
		t.Fatal(n, err)
	}
	run("", `mutation{products(where:{name:{eq:"Public"}},delete:true){id}}`, true)
	if err := tx.QueryRow("SELECT count(*) FROM app_products WHERE name='Public' AND tenant_id='A'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	run("reader", both, true)
	run("reader", `{products{price}}`, false)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	counter := &queryCounter{Runner: tx, match: []string{"app_public_policies"}}
	if res := api.ExecuteOn(ctx, counter, `{a:products(id:1){name} b:products(id:2){stock}}`, "", nil); len(res.Errors) > 0 || counter.queries != 1 {
		t.Fatal(res.Errors, counter.queries)
	}
	run("admin", `mutation{policies(id:859,update:{state:"paused"}){id}}`, true)
	run("reader", both, false)
	run("reader", `{products{stock}}`, true)
	run("admin", `mutation{policies(id:859,update:{state:"active",accessLevel:"reader"}){id}}`, true)
	run("", `{products{price}}`, false)
	run("reader", `{products{price}}`, false)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[859,860],expectedIds:[860]}])}`, true)
	run("reader", `{products{price}}`, true)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[860],expectedIds:[859,860]}])}`, true)
	run("admin", `mutation{accounts(id:"reader",update:{role:"reader"}){id} setRolePolicies(changes:[{id:1,ids:[],expectedIds:[1]}])}`, true)
	run("reader", both, false)
	run("reader", `{products{stock}}`, true)
}

// The host's low stock view is an independent SQL oracle for a read policy.
// The sample's normal product permissions remain unchanged.
func policyStock(t *testing.T) {
	db, d := storageDB(t)
	cfg := config(db, d, security{}, nil)
	authorize := cfg.Policy
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		g, err := authorize(ctx, a)
		if err == nil && a.Resource == "AppProducts" {
			if g.Match == nil {
				g.Match = map[string]any{}
			}
			g.Match["stock"] = engine.ReadComparison{Operator: "lt", Value: 20}
		}
		return g, err
	}
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM app_low_stock WHERE tenant_id='A'").Scan(&count); err != nil || count == 0 {
		t.Fatal(err, count)
	}
	res := api.Execute(ctx, `{products(orderBy:{id:asc},limit:200){id name stock} lowStock(orderBy:{id:asc},limit:200){id name stock} total:products{countRows}}`, "", nil)
	data, ok := res.Data.(map[string]any)
	if !ok || len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	actual, _ := json.Marshal(data["products"])
	expected, _ := json.Marshal(data["lowStock"])
	total, _ := json.Marshal(data["total"])
	if string(actual) != string(expected) || len(data["products"].([]any)) != min(count, 200) || string(total) != fmt.Sprintf(`[{"countRows":"%d"}]`, count) {
		t.Fatal(string(actual), string(expected), string(total), count)
	}
}

func TestPolicies(t *testing.T) {
	t.Run("stock", policyStock)
	t.Run("public", policyPublic)
	t.Run("ruleRace", policyRuleRace)
	t.Run("ruleWrites", policyRuleWrites)
	t.Run("ruleBatches", policyRuleBatches)
	t.Run("accessRules", policyAccessRules)
	t.Run("subscription", policySubscription)
	t.Run("fields", policyFields)
	t.Run("categories", policyCategories)
	t.Run("articleCategories", policyArticleCategories)
	t.Run("articleAuthors", policyArticleAuthors)
	t.Run("articleChildren", policyArticleChildren)
	t.Run("validation", policyValidation)
	t.Run("defaults", policyDefaults)
	tx, api, run := policyFixture(t)
	check := func(query string, n int) {
		t.Helper()
		var got int
		if err := tx.QueryRow(query).Scan(&got); err != nil || got != n {
			t.Fatal(query, got, err)
		}
	}
	const edit = `mutation{products(id:1,update:{stock:34}){id}}`
	const read = `{products(id:1){stock}}`
	for _, doc := range []string{`{policies{id}}`, `{permissions{id}}`, `mutation{setAccountPolicies(changes:[{id:"editor",ids:[3]}])}`, `mutation{setRolePolicies(changes:[{id:2,ids:[3]}])}`} {
		run("editor", doc, false)
	}
	run("admin", `mutation{policies(insert:[{id:830,name:"Catalog"},{id:831,name:"Inventory"}]){id}}`, true)
	run("admin", `mutation{permissions(insert:[{policy:{connect:830},collection:"products",operation:"read"},{policy:{connect:831},collection:"products",operation:"update"}]){id}}`, true)
	run("admin", `mutation{accounts(id:"reader",update:{role:null}){id}}`, true)
	run("reader", read, false)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[830,831],expectedIds:[]}])}`, true)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[],expectedIds:[830]}])}`, false)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[4]}])}`, false)
	run("admin", `mutation{setRolePolicies(changes:[{id:4,ids:[830]}])}`, false)
	run("admin", `mutation{permissions(insert:{policy:{connect:831},collection:"accounts",operation:"update"}){id}}`, false)
	run("admin", `{policies(id:830){accounts{id} roles{id} permissions{operation}} accounts(id:"reader"){policies{name}}}`, true)
	check("SELECT count(*) FROM app_account_policies WHERE account_id='reader' AND policy_id IN (830,831) AND tenant_id='A'", 2)
	run("reader", read, true)
	const edits = "SELECT count(*) FROM app_events WHERE collection='products' AND item_id=1 AND actor='reader' AND event='UPDATE'"
	var before int
	if err := tx.QueryRow(edits).Scan(&before); err != nil {
		t.Fatal(err)
	}
	run("reader", edit, true)
	run("reader", `{articles{id}}`, false)
	run("reader", `mutation{products(id:1,delete:true){id}}`, false)
	run("reader", `mutation{setProductTags(changes:[{id:1,ids:[]}])}`, false)
	check("SELECT stock FROM app_products WHERE id=1", 34)
	check(edits, before+1)
	run("admin", `mutation{policies(id:831,update:{state:"paused"}){id}}`, true)
	run("reader", edit, false)
	run("admin", `mutation{policies(id:831,update:{state:"active"}){id} setRolePolicies(changes:[{id:1,ids:[1,831],expectedIds:[1]}])}`, true)
	run("admin", `mutation{roles(insert:{name:"Child",parentId:1}){id} accounts(id:"reader",update:{role:"Child"}){id}}`, true)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	counter := &queryCounter{Runner: tx, match: []string{""}}
	if res := api.ExecuteOn(ctx, counter, `{products(id:1){stock} articles{id}}`, "", nil); len(res.Errors) > 0 || counter.queries != 2 {
		t.Fatal(res.Errors, counter.queries)
	}
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[],expectedIds:[830,831]}])}`, true)
	run("reader", edit, true)
	run("admin", `mutation{restrictions(insert:{role:"Child",collection:"products",operation:"update",fieldName:"stock"}){id}}`, true)
	run("reader", edit, false)
	run("admin", `mutation{policies(id:831,delete:true){id}}`, true)
	check("SELECT count(*) FROM app_permissions WHERE policy_id=831", 0)
	check("SELECT count(*) FROM app_role_policies WHERE policy_id=831", 0)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[3]}])}`, true)
	if _, err := tx.Exec("INSERT INTO app_shares(id,tenant_id,owner_id,name,starts,ends,use_limit,product_id) VALUES('direct','A','reader','Direct',0,0,0,1)"); err != nil {
		t.Fatal(err)
	}
	const valid = "SELECT count(*) FROM app_shares WHERE id='direct' AND " + ownerActive
	check(valid, 1)
	run("admin", `mutation{setAccountPolicies(changes:[{id:"reader",ids:[]}])}`, true)
	check(valid, 0)
}

func policySubscription(t *testing.T) {
	db, d := storageDB(t)
	cfg := config(db, d, security{}, nil)
	cfg.Refresh = 20 * time.Millisecond
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	admin := context.WithValue(t.Context(), identity{}, session{id: "admin"})
	change := func(doc string) {
		t.Helper()
		if res := api.Execute(admin, doc, "", nil); len(res.Errors) != 0 {
			t.Fatal(res.Errors)
		}
	}
	change(`mutation{setAccountPolicies(changes:[{id:"reader",ids:[1],expectedIds:[]}]) setRolePolicies(changes:[{id:1,ids:[],expectedIds:[1]}])}`)
	defer change(`mutation{setRolePolicies(changes:[{id:1,ids:[1]}]) setAccountPolicies(changes:[{id:"reader",ids:[]}])}`)
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, session{id: "reader"}), 5*time.Second)
	defer cancel()
	stream, err := api.Subscribe(ctx, `subscription{products{countRows}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-stream; first == nil || len(first.Errors) > 0 {
		t.Fatal(first)
	}
	change(`mutation{setAccountPolicies(changes:[{id:"reader",ids:[],expectedIds:[1]}])}`)
	if last := <-stream; last == nil || len(last.Errors) != 1 || last.Errors[0].Message != "access denied" {
		t.Fatal(last)
	}
	if _, open := <-stream; open || ctx.Err() != nil {
		t.Fatal("subscription did not close after policy removal")
	}
}

// Each extra policy is reachable through both the account and its role.
// The number of effective grants stays fixed as the bindings grow.
func BenchmarkAccountPolicies(b *testing.B) {
	for _, tc := range []struct {
		name                string
		assigned, unrelated int
		defaults            bool
		categories          int
	}{
		{"0", 0, 0, false, 0}, {"1", 1, 0, false, 0}, {"32", 32, 0, false, 0},
		{"category", 1, 0, true, 0}, {"category_unrelated", 1, 1000, true, 0}, {"category_shared", 32, 0, true, 0},
		{"scope_single", 1, 0, false, 32}, {"scope_separate", 32, 0, false, 32},
	} {
		b.Run(tc.name, func(b *testing.B) {
			db, d := storageDB(b)
			tx, err := db.BeginTx(b.Context(), nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			exec := func(stmt string) {
				if _, err := tx.Exec(stmt); err != nil {
					b.Fatal(err)
				}
			}
			for i := range tc.assigned + tc.unrelated {
				id := strconv.Itoa(900 + i)
				exec("INSERT INTO app_policies(id,tenant_id,name) VALUES(" + id + ",'A','Policy" + id + "')")
				if tc.defaults {
					exec("INSERT INTO app_field_defaults(id,tenant_id,policy_id,collection,field_name,category_id) VALUES(" + id + ",'A'," + id + ",'products','categoryId',2)")
				}
				if i < tc.assigned {
					exec("INSERT INTO app_account_policies(account_id,policy_id,tenant_id) VALUES('reader'," + id + ",'A')")
					exec("INSERT INTO app_role_policies(role_id,policy_id,tenant_id) VALUES(1," + id + ",'A')")
					if tc.categories == 0 {
						exec("INSERT INTO app_permissions(tenant_id,policy_id,collection,operation) VALUES('A'," + id + ",'products','update')")
					}
				}
			}
			for i := range tc.categories {
				id, policy := strconv.Itoa(900+i), strconv.Itoa(900+i%tc.assigned)
				exec("INSERT INTO app_categories VALUES(" + id + ",'A','Group" + id + "')")
				exec("INSERT INTO app_permissions(tenant_id,policy_id,collection,operation,category_id) VALUES('A'," + policy + ",'products','update'," + id + ")")
			}
			ctx, where := b.Context(), "a.id="+d.Bind(1)
			for b.Loop() {
				who, err := account(ctx, tx, "", where, "reader")
				scope, ok := who.permissions[permission{"products", "update"}]
				if err != nil || !who.read || ok != (tc.assigned > 0) || tc.categories > 0 && (scope == nil || len(scope.rows) != tc.categories) {
					b.Fatal("unexpected grants", err)
				}
				if tc.defaults && who.defaults["products"]["category_id"] != int64(2) {
					b.Fatal("missing category default")
				}
			}
		})
	}
}

func policyFields(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
		policies(insert:[{id:832,name:"Warehouse"},{id:833,name:"Labels"}]){id}
		accounts(id:"reader",update:{role:null}){id}
		setAccountPolicies(changes:[{id:"reader",ids:[832,833],expectedIds:[]}])
	}`, true)
	run("admin", `mutation{permissions(insert:[
		{policy:{connect:832},collection:"authors",operation:"read",fieldName:"name"}
		{policy:{connect:832},collection:"authors",operation:"create",fieldName:"name"}
		{policy:{connect:832},collection:"authors",operation:"delete",fieldName:"*"}
		{policy:{connect:832},collection:"products",operation:"read",fieldName:"name"}
		{policy:{connect:832},collection:"products",operation:"read",fieldName:"stock"}
		{policy:{connect:832},collection:"products",operation:"update",fieldName:"stock"}
		{policy:{connect:833},collection:"products",operation:"read",fieldName:"material"}
		{policy:{connect:833},collection:"products",operation:"update",fieldName:"material"}
	]){id}}`, true)
	for _, input := range []string{`operation:"delete",fieldName:"stock"`, `operation:"read",fieldName:"title"`, `operation:"update",fieldName:"Stock"`, `operation:"update",fieldName:"stock"`} {
		run("admin", `mutation{permissions(insert:{policy:{connect:832},collection:"products",`+input+`}){id}}`, false)
	}
	run("reader", `mutation{authors(insert:{name:"FieldOnly"}){id name}}`, true)
	run("reader", `mutation{authors(insert:[{name:"BlockedBatch"},{name:"BlockedBatch",bio:"x"}]){id}}`, false)
	var authors int
	if err := tx.QueryRow("SELECT count(*) FROM app_authors WHERE tenant_id='A' AND name IN ('FieldOnly','BlockedBatch')").Scan(&authors); err != nil || authors != 1 {
		t.Fatal(authors, err)
	}
	run("reader", `mutation{authors(where:{bio:{eq:"x"}},delete:true){id}}`, false)
	run("reader", `mutation{authors(where:{name:{eq:"FieldOnly"}},delete:true){id}}`, true)
	run("reader", `{products(orderBy:{stock:asc}){id name stock material} total:products{countRows sumStock}}`, true)
	run("reader", `mutation{products(id:1,update:{stock:43,mergeSpecs:{material:"paper"}}){id stock material}}`, true)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	for _, doc := range []string{
		`{products{price}}`, `{products{discounted(percent:5)}}`, `{products{sumPrice}}`,
		`{products(where:{price:{gt:0}}){countRows}}`, `{products(orderBy:{price:asc}){id}}`,
		`{products{specs material}}`, `{products(where:{specs:{weightGrams:{gt:0}}}){id}}`,
		`mutation{products(id:1,update:{stock:44,price:1}){id}}`,
		`mutation{products(id:1,update:{mergeSpecs:{weightGrams:100,material:"x"}}){id}}`,
		`mutation{products(where:{price:{gt:0}},update:{stock:44}){id}}`,
	} {
		res := api.ExecuteOn(ctx, tx, doc, "", nil)
		if len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
			t.Fatal(doc, res.Errors)
		}
	}
	var stock int
	if err := tx.QueryRow("SELECT stock FROM app_products WHERE id=1").Scan(&stock); err != nil || stock != 43 {
		t.Fatal(stock, err)
	}
	run("admin", `mutation{policies(id:833,update:{state:"paused"}){id}}`, true)
	run("reader", `{products{id stock}}`, true)
	run("reader", `{products{material}}`, false)
	run("admin", `mutation{permissions(insert:{policy:{connect:832},collection:"products",operation:"read"}){id}}`, true)
	run("reader", `{products{price material}}`, true)
	run("reader", `mutation{products(id:1,update:{price:2}){id}}`, false)
}

func policyCategories(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
		policies(insert:[{id:834,name:"Life"},{id:835,name:"Travel"}]){id}
		accounts(id:"reader",update:{role:null}){id}
		setAccountPolicies(changes:[{id:"reader",ids:[834,835],expectedIds:[]}])
		products(insert:[
			{name:"CategoryScope",price:28202,stock:28606,category:{connect:2}}
			{name:"CategoryScope",price:28303,stock:28707,category:{connect:3}}
			{name:"CategoryScope",price:1,stock:8,category:{connect:1}}
		]){id}
	}`, true)
	run("admin", `mutation{permissions(insert:[
		{policy:{connect:834},collection:"products",operation:"read",fieldName:"name",category:{connect:3}}
		{policy:{connect:834},collection:"products",operation:"read",fieldName:"stock",category:{connect:3}}
		{policy:{connect:834},collection:"products",operation:"create",fieldName:"*",category:{connect:3}}
		{policy:{connect:834},collection:"products",operation:"update",fieldName:"stock",category:{connect:3}}
		{policy:{connect:835},collection:"products",operation:"read",fieldName:"name",category:{connect:2}}
		{policy:{connect:835},collection:"products",operation:"read",fieldName:"price",category:{connect:2}}
		{policy:{connect:835},collection:"products",operation:"update",fieldName:"stock",category:{connect:2}}
	]){id}}`, true)
	for _, doc := range []string{
		`mutation{permissions(insert:{policy:{connect:834},collection:"authors",operation:"read",category:{connect:2}}){id}}`,
		`mutation{permissions(insert:{policy:{connect:834},collection:"products",operation:"read",category:{connect:4}}){id}}`,
	} {
		run("admin", doc, false)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	const where = `where:{name:{eq:"CategoryScope"}}`
	query := func(doc string, expected int) {
		t.Helper()
		res := api.ExecuteOn(ctx, tx, doc, "", nil)
		if len(res.Errors) != 0 || len(res.Data.(map[string]any)["products"].([]any)) != expected {
			t.Fatal(doc, res.Errors, res.Data)
		}
	}
	query(`{products(`+where+`){id name}}`, 2)
	query(`{products(`+where+`){name price}}`, 1)
	// Only category 2 may match a price, and only category 3 may match stock.
	for _, term := range []string{"28202", "28303", "28606", "28707"} {
		var expected int
		if err := tx.QueryRow("SELECT count(*) FROM app_products WHERE tenant_id='A' AND name='CategoryScope' AND ((category_id=2 AND price=" + term + ") OR (category_id=3 AND stock=" + term + "))").Scan(&expected); err != nil {
			t.Fatal(err)
		}
		query(`{products(`+where+`,search:"`+term+`"){id name}}`, expected)
	}
	query(`{products(`+where+`){name stock}}`, 1)
	run("reader", `{products{stock price}}`, false)
	query(`mutation{products(where:{name:{eq:"CategoryScope"},stock:{gt:0}},update:{stock:55}){id}}`, 1)
	query(`mutation{products(`+where+`,update:{stock:44}){id}}`, 2)
	run("reader", `mutation{products(insert:{name:"CategoryPreset",price:2}){id}}`, true)
	check := func(sql string, expected int) {
		t.Helper()
		var n int
		if err := tx.QueryRow(sql).Scan(&n); err != nil || n != expected {
			t.Fatal(sql, n, err)
		}
	}
	check("SELECT count(*) FROM app_products WHERE name='CategoryScope' AND ((category_id IN (2,3) AND stock=44) OR (category_id=1 AND stock=8))", 3)
	check("SELECT count(*) FROM app_products WHERE name='CategoryPreset' AND category_id=3 AND tenant_id='A'", 1)
	run("admin", `mutation{permissions(insert:{policy:{connect:835},collection:"products",operation:"create",category:{connect:2}}){id}}`, true)
	run("reader", `mutation{products(insert:{name:"Ambiguous",price:1}){id}}`, false)
	run("admin", `mutation{policies(id:835,update:{state:"paused"}){id}}`, true)
	query(`{products(`+where+`){id name}}`, 1)
	// A single policy can grant several categories for one field. Reject
	// exact duplicates, including an unrestricted rule whose category is NULL.
	run("admin", `{permissions{categoryKey}}`, false)
	const travel = `mutation{permissions(insert:{policy:{connect:834},collection:"products",operation:"read",fieldName:"name",category:{connect:2}}){id}}`
	run("admin", travel, true)
	run("admin", travel, false)
	run("admin", `mutation{permissions(insert:{policy:{connect:834},collection:"products",operation:"create",category:{connect:2}}){id}}`, true)
	run("reader", `mutation{products(insert:{name:"AmbiguousSinglePolicy",price:1}){id}}`, false)
	check("SELECT count(*) FROM app_products WHERE name='AmbiguousSinglePolicy'", 0)
	run("admin", `mutation{permissions(where:{policyId:{eq:834},fieldName:{eq:"name"},categoryId:{eq:2}},update:{category:{connect:3}}){id}}`, false)
	const global = `mutation{permissions(insert:{policy:{connect:834},collection:"authors",operation:"read"}){id}}`
	run("admin", global, true)
	run("admin", global, false)
	check("SELECT count(*) FROM app_permissions WHERE policy_id=834 AND field_name='name' AND category_id IN (2,3)", 2)
	query(`{products(`+where+`){id name}}`, 2)
	query(`{products(`+where+`){name stock}}`, 1)
	run("admin", `mutation{permissions(where:{policyId:{eq:834},categoryId:{eq:2}},delete:true){id}}`, true)
	query(`{products(`+where+`){id name}}`, 1)
	run("admin", `mutation{
		accounts(id:"reader",update:{role:"reader"}){id}
		restrictions(insert:{role:"reader",collection:"products",operation:"scope",category:{connect:2}}){id}
	}`, true)
	run("reader", `mutation{products(`+where+`,update:{stock:60}){id}}`, false)
	run("admin", `mutation{policies(id:835,update:{state:"active"}){id}}`, true)
	query(`mutation{products(`+where+`,update:{stock:60}){id}}`, 1)
	check("SELECT count(*) FROM app_products WHERE name='CategoryScope' AND stock=60 AND category_id=2", 1)
}

func policyArticleCategories(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
 policies(insert:[{id:880,name:"ArticlesTravel"},{id:881,name:"ArticlesDesign"}]){id}
 accounts(id:"reader",update:{role:null}){id}
 setAccountPolicies(changes:[{id:"reader",ids:[880,881],expectedIds:[]}])
 articles(insert:{title:"No category"}){id}
 permissions(insert:[
 {policy:{connect:880},collection:"articles",operation:"read",fieldName:"title",category:{connect:2}}
 {policy:{connect:880},collection:"articles",operation:"read",fieldName:"body",category:{connect:2}}
 {policy:{connect:880},collection:"articles",operation:"create",fieldName:"*",category:{connect:2}}
 {policy:{connect:880},collection:"articles",operation:"update",fieldName:"*",category:{connect:2}}
 {policy:{connect:880},collection:"articles",operation:"delete",fieldName:"*",category:{connect:2}}
 {policy:{connect:881},collection:"articles",operation:"read",fieldName:"title",category:{connect:1}}
 ]){id}
 }`, true)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	if _, err := tx.Exec("UPDATE app_articles SET body='ArticleScopeProbe' WHERE tenant_id='A' AND id IN (1,2)"); err != nil {
		t.Fatal(err)
	}
	result := api.ExecuteOn(ctx, tx, `{articles(search:"ArticleScopeProbe"){id} n:articles(search:"ArticleScopeProbe"){countRows}}`, "", nil)
	if len(result.Errors) != 0 || fmt.Sprint(result.Data) != "map[articles:[map[id:2]] n:[map[countRows:1]]]" {
		t.Fatal(result.Errors, result.Data)
	}
	for fields, filter := range map[string]string{"title": "category_id IN (1,2)", "title body": "category_id=2"} {
		res := api.ExecuteOn(ctx, tx, "{articles(limit:200){id "+fields+"}}", "", nil)
		var n int
		if err := tx.QueryRow("SELECT COUNT(*) FROM app_articles WHERE tenant_id='A' AND " + filter).Scan(&n); err != nil || len(res.Errors) > 0 || len(res.Data.(map[string]any)["articles"].([]any)) != n {
			t.Fatal(fields, n, err, res.Errors)
		}
	}
	run("reader", `mutation{articles(insert:{title:"Assigned"}){id}}`, true)
	run("reader", `mutation{articles(insert:{title:"Override",category:null}){id}}`, false)
	run("reader", `mutation{articles(id:2,update:{category:{connect:1}}){id}}`, false)
	run("reader", `mutation{articles(where:{id:{in:[2,4,6]}},update:{title:"Edited"}){id}}`, true)
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM app_articles WHERE (title='Edited' AND id=2) OR (title='Assigned' AND category_id=2 AND status='draft')").Scan(&n); err != nil || n != 2 {
		t.Fatal(err, n)
	}
	if err := tx.QueryRow("SELECT COUNT(*) FROM app_articles WHERE title='Edited'").Scan(&n); err != nil || n != 1 {
		t.Fatal(err, n)
	}
	run("reader", `mutation{articles(where:{title:{eq:"Assigned"}},delete:true){id}}`, true)
	if err := tx.QueryRow("SELECT COUNT(*) FROM app_articles WHERE title='Assigned'").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	run("admin", `mutation{policies(id:880,update:{state:"paused"}){id}}`, true)
	run("reader", `{articles{body}}`, false)
	run("reader", `mutation{articles(insert:{title:"Paused"}){id}}`, false)
}

func policyValidation(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
		policies(insert:[{id:836,name:"Weight"},{id:837,name:"Stock"}]){id}
		setRolePolicies(changes:[{id:2,ids:[2,836],expectedIds:[2]}])
		setAccountPolicies(changes:[{id:"editor",ids:[837],expectedIds:[]}])
	}`, true)
	run("admin", `mutation{validations(insert:[
		{policy:{connect:836},collection:"products",operation:"update",fieldName:"weightGrams",rule:"maximum",threshold:500}
		{policy:{connect:837},collection:"products",operation:"update",fieldName:"stock",rule:"minimum",threshold:5}
		{policy:{connect:837},collection:"products",operation:"create",fieldName:"name",rule:"maximum",threshold:2}
	]){id}}`, true)
	run("admin", `mutation{validations(insert:[
		{policy:{connect:836},collection:"products",operation:"update",fieldName:"material",rule:"required"}
		{policy:{connect:837},collection:"authors",operation:"create",fieldName:"bio",rule:"required"}
	]){id}}`, true)
	run("editor", `{validations{id}}`, false)
	for _, input := range []string{
		`fieldName:"stock",rule:"maximum"`, `fieldName:"stock",rule:"required",threshold:2`,
		`fieldName:"title",rule:"required"`, `fieldName:"categoryId",rule:"minimum",threshold:2`,
	} {
		run("admin", `mutation{validations(insert:{policy:{connect:836},collection:"products",operation:"update",`+input+`}){id}}`, false)
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor"})
	reject := func(doc, code string) {
		t.Helper()
		if _, err := tx.Exec("SAVEPOINT invalid_input"); err != nil {
			t.Fatal(err)
		}
		res := api.ExecuteOn(ctx, tx, doc, "", nil)
		if len(res.Errors) != 1 || res.Errors[0].Message != "validation "+code {
			t.Fatal(doc, res.Errors)
		}
		if _, err := tx.Exec("ROLLBACK TO SAVEPOINT invalid_input"); err != nil {
			t.Fatal(err)
		}
	}
	reject(`mutation{products(id:1,update:{stock:4}){id}}`, "minimum stock 5")
	reject(`mutation{products(id:1,update:{mergeSpecs:{weightGrams:501}}){id}}`, "maximum weightGrams 500")
	reject(`mutation{products(id:1,update:{mergeSpecs:{removeKeys:[material]}}){id}}`, "required material")
	reject(`mutation{products(changes:[{id:1,patch:{mergeSpecs:{material:null}}}]){id}}`, "required material")
	reject(`mutation{products(insert:[{name:"茶杯",price:2},{name:"陶瓷杯",price:3}]){id}}`, "maximum name 2")
	reject(`mutation{authors(insert:{name:"MissingBio"}){id}}`, "required bio")
	reject(`mutation{authors(insert:{name:"BlankBio",bio:"  "}){id}}`, "required bio")
	run("editor", `mutation{products(insert:{name:"茶杯",price:8}){id}}`, true)
	run("editor", `mutation{products(id:1,update:{stock:5,mergeSpecs:{weightGrams:500}}){id}}`, true)
	run("admin", `mutation{policies(id:837,update:{state:"paused"}){id}}`, true)
	run("editor", `mutation{products(id:1,update:{stock:4}){id}}`, true)
	reject(`mutation{products(id:1,update:{mergeSpecs:{weightGrams:501}}){id}}`, "maximum weightGrams 500")
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM app_products WHERE tenant_id='A' AND id=1 AND stock=4").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func policyDefaults(t *testing.T) {
	tx, _, run := policyFixture(t)
	run("admin", `mutation{policies(insert:[{id:870,name:"DefaultA"},{id:871,name:"DefaultB"}]){id}}`, true)
	run("editor", `mutation{fieldDefaults(insert:{policy:{connect:870},collection:"products",fieldName:"stock",integerValue:9}){id}}`, false)
	for _, data := range []string{`fieldName:"categoryId",category:{connect:4}`, `fieldName:"categoryId",integerValue:1`, `fieldName:"price",integerValue:1`, `fieldName:"stock",integerValue:-1`, `fieldName:"stock",textValue:"7"`, `fieldName:"stock",integerValue:7,textValue:"7"`} {
		run("admin", `mutation{fieldDefaults(insert:{policy:{connect:870},collection:"products",`+data+`}){id}}`, false)
	}
	run("admin", `mutation{
  fieldDefaults(insert:[{policy:{connect:870},collection:"products",fieldName:"stock",integerValue:9},{policy:{connect:871},collection:"products",fieldName:"stock",integerValue:9}]){id}
  setRolePolicies(changes:[{id:2,ids:[2,870],expectedIds:[2]}])
  setAccountPolicies(changes:[{id:"editor",ids:[871],expectedIds:[]}])
 }`, true)
	const add = `mutation{products(insert:{name:"Role default",price:2}){id}}`
	run("editor", add, true)
	var n int
	if err := tx.QueryRow("SELECT stock FROM app_products WHERE tenant_id='A' AND name='Role default'").Scan(&n); err != nil || n != 9 {
		t.Fatal(err, n)
	}
	run("admin", `mutation{fieldDefaults(insert:{policy:{connect:871},collection:"articles",fieldName:"categoryId",category:{connect:2}}){id}}`, true)
	run("editor", `mutation{articles(insert:[{title:"Inherited"},{title:"Chosen",category:{connect:1}},{title:"Cleared",category:null}]){id}}`, true)
	if err := tx.QueryRow("SELECT COUNT(*) FROM app_articles WHERE tenant_id='A' AND ((title='Inherited' AND category_id=2) OR (title='Chosen' AND category_id=1) OR (title='Cleared' AND category_id IS NULL))").Scan(&n); err != nil || n != 3 {
		t.Fatal(err, n)
	}
	run("admin", `mutation{fieldDefaults(insert:{policy:{connect:871},collection:"products",fieldName:"categoryId",category:{connect:2}}){id} restrictions(insert:{role:"editor",collection:"products",operation:"scope",category:{connect:1}}){id}}`, true)
	run("editor", `mutation{products(insert:{name:"Scope conflict",price:2}){id}}`, false)
	run("admin", `mutation{restrictions(where:{role:{eq:"editor"},operation:{eq:"scope"}},delete:true){id}}`, true)
	run("admin", `mutation{fieldDefaults(where:{policyId:{eq:870}},update:{integerValue:3}){id}}`, true)
	run("editor", add, false)
	run("editor", `mutation{products(insert:{name:"Override",price:2,stock:1}){id}}`, true)
	run("admin", `mutation{policies(id:870,delete:true){id} restrictions(insert:{role:"editor",collection:"products",operation:"create",fieldName:"stock"}){id}}`, true)
	run("editor", add, false)
}

func policyArticleAuthors(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
 policies(insert:{id:882,name:"ByAuthor"}){id}
 accounts(id:"reader",update:{role:null}){id}
 setAccountPolicies(changes:[{id:"reader",ids:[882],expectedIds:[]}])
 articles(insert:[
 {title:"Pair11",category:{connect:1},author:{connect:1}}
 {title:"Pair12",category:{connect:1},author:{connect:2}}
 {title:"Pair21",category:{connect:2},author:{connect:1}}
 {title:"Pair22",category:{connect:2},author:{connect:2}}
 ]){id}
 permissions(insert:[
 {policy:{connect:882},collection:"articles",operation:"read",fieldName:"title",category:{connect:1},author:null}
 {policy:{connect:882},collection:"articles",operation:"read",fieldName:"body",category:null,author:{connect:2}}
 {policy:{connect:882},collection:"articles",operation:"update",fieldName:"body",category:{connect:1},author:{connect:2}}
 {policy:{connect:882},collection:"articles",operation:"update",fieldName:"body",category:{connect:2},author:{connect:1}}
 ]){id}
 }`, true)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	const filter = `where:{title:{in:["Pair11","Pair12","Pair21","Pair22"]}}`
	res := api.ExecuteOn(ctx, tx, `{articles(`+filter+`){title body}}`, "", nil)
	if len(res.Errors) != 0 {
		t.Fatal(res.Errors)
	}
	rows := res.Data.(map[string]any)["articles"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["title"] != "Pair12" {
		t.Fatal(rows)
	}
	check := func(want int) {
		t.Helper()
		run("reader", `mutation{articles(`+filter+`,update:{body:"assigned"}){id}}`, true)
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM app_articles WHERE body='assigned' AND title IN ('Pair12','Pair21')").Scan(&n); err != nil || n != want {
			t.Fatal(err, n)
		}
		if err := tx.QueryRow("SELECT count(*) FROM app_articles WHERE body='assigned' AND title IN ('Pair11','Pair22')").Scan(&n); err != nil || n != 0 {
			t.Fatal(err, n)
		}
	}
	check(1)
	run("admin", `mutation{permissions(insert:{policy:{connect:882},collection:"articles",operation:"read",fieldName:"title",category:{connect:2}}){id}}`, true)
	check(2)
	for _, doc := range []string{
		`mutation{permissions(insert:{policy:{connect:882},collection:"products",operation:"read",author:{connect:1}}){id}}`,
		`mutation{permissions(insert:{policy:{connect:882},collection:"articles",operation:"read",author:{connect:4}}){id}}`,
	} {
		run("admin", doc, false)
	}
}

func policyArticleChildren(t *testing.T) {
	tx, api, run := policyFixture(t)
	run("admin", `mutation{
 policies(insert:{id:883,name:"ChildScope"}){id}
 translations(insert:[
 {article:{connect:2},locale:"fr",title:"ScopedFr"}
 {article:{connect:4},locale:"fr",title:"ScopedFr"}
 {article:{connect:6},locale:"fr",title:"ScopedFr"}
 ]){id}
 permissions(insert:{policy:{connect:883},collection:"articles",operation:"read",category:{connect:2},author:{connect:1}}){id}
 child:permissions(insert:[
 {policy:{connect:883},collection:"translations",operation:"read"}
 {policy:{connect:883},collection:"translations",operation:"update"}
 {policy:{connect:883},collection:"translations",operation:"delete"}
 {policy:{connect:883},collection:"comments",operation:"read"}
 {policy:{connect:883},collection:"comments",operation:"create"}
 {policy:{connect:883},collection:"comments",operation:"update"}
 {policy:{connect:883},collection:"comments",operation:"delete"}
 ]){id}
 accounts(id:"reader",update:{role:null}){id}
 setAccountPolicies(changes:[{id:"reader",ids:[883],expectedIds:[]}])
 }`, true)
	const insert = `mutation{comments(insert:{article:{connect:2},body:"ScopedComment"}){id}}`
	run("reader", insert, true)
	run("reader", `mutation{comments(insert:{article:{connect:4},body:"Outside"}){id}}`, false)
	run("admin", `mutation{comments(insert:{article:{connect:2},body:"OtherAuthor"}){id}}`, true)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "reader"})
	check := func(doc string, key string, want int) {
		t.Helper()
		res := api.ExecuteOn(ctx, tx, doc, "", nil)
		if len(res.Errors) != 0 || len(res.Data.(map[string]any)[key].([]any)) != want {
			t.Fatal(doc, res)
		}
	}
	check(`{translations(where:{title:{eq:"ScopedFr"}}){id}}`, "translations", 1)
	check(`mutation{translations(where:{title:{eq:"ScopedFr"}},update:{body:"edited"}){id}}`, "translations", 1)
	check(`mutation{comments(where:{articleId:{eq:2}},update:{body:"changed"}){id}}`, "comments", 1)
	run("admin", `mutation{permissions(where:{policyId:{eq:883},collection:{eq:"articles"}},update:{category:{connect:1}}){id}}`, true)
	check(`{comments(where:{articleId:{eq:2}}){id}}`, "comments", 0)
	check(`mutation{comments(where:{articleId:{eq:2}},delete:true){id}}`, "comments", 0)
	check(`mutation{translations(where:{title:{eq:"ScopedFr"}},delete:true){id}}`, "translations", 1)
	for query, want := range map[string]int{
		"SELECT count(*) FROM app_translations WHERE title='ScopedFr'":                                                                               2,
		"SELECT count(*) FROM app_translations WHERE title='ScopedFr' AND ((article_id=2 AND body='edited') OR (article_id=6 AND body IS NULL))":     2,
		"SELECT count(*) FROM app_comments WHERE article_id=2 AND ((author='reader' AND body='changed') OR (author='admin' AND body='OtherAuthor'))": 2,
		"SELECT count(*) FROM app_comments WHERE body='Outside'":                                                                                     0,
	} {
		var n int
		if err := tx.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Fatal(query, err, n)
		}
	}
}

func TestDigestBoundaries(t *testing.T) {
	for _, size := range []int{0, 32 << 10, 32<<10 + 1, 64 << 10, 64<<10 + 17} {
		data := strings.Repeat("汉字abc", size/9+1)[:size]
		want := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		if digest(data) != want || digest([]byte(data)) != want {
			t.Fatal(size)
		}
	}
}
