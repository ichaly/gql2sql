package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fileTransport func(*http.Request) (*http.Response, error)

func (my fileTransport) RoundTrip(r *http.Request) (*http.Response, error) { return my(r) }

func TestAIFile(t *testing.T) {
	db, d := storageDB(t)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const pdf = "%PDF-1.4\nexample\n%%EOF"
	const second = "%PDF-1.4\nsecond\n%%EOF"
	type row = map[string]any
	var uploads, chats atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Error("provider auth")
		}
		switch r.URL.Path {
		case "/v1/files":
			uploads.Add(1)
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer f.Close()
			data, err := io.ReadAll(f)
			name := "file-demo"
			if string(data) == second {
				name = "file-other"
			}
			if string(data) != second && string(data) != pdf || err != nil || h.Filename != "attachment.pdf" || h.Header.Get("Content-Type") != "application/pdf" {
				t.Error("incorrect attachment")
			}
			fmt.Fprintf(w, `{"id":"%s","bytes":%d}`, name, len(data))
		case "/v1/chat/completions":
			call := chats.Add(1)
			var body struct{ Messages []row }
			want := []row{{"role": "user", "content": []any{row{"type": "text", "text": "read"}, row{"type": "file", "file": row{"file_id": "file-demo"}}}}}
			if call == 2 {
				want[0]["content"] = []any{row{"type": "text", "text": "read"}, row{"type": "file", "file": row{"file_id": "file-other"}}, row{"type": "file", "file": row{"file_id": "file-demo"}}}
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || !reflect.DeepEqual(body.Messages, want) {
				t.Error("attachment message")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			t.Error("unexpected request")
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	g := generation{endpoint: ai.OpenAIChat, model: "test", key: "test", transport: fileTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.openai.com" {
			t.Error("destination")
		}
		r = r.Clone(r.Context())
		r.URL.Host = u.Host
		return srv.Client().Transport.RoundTrip(r)
	})}
	cfg := config(d, security{}, nil)
	var revoke, partial atomic.Bool
	var checks atomic.Int32
	policy := cfg.Policy
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		g, err := policy(ctx, a)
		if err == nil && a.Resource == "AppAsset" && a.Action == "get" && slices.Contains(a.Reads, "file_data") {
			checks.Add(1)
			if revoke.Load() {
				return engine.Grant{}, unavailable
			}
			if partial.Load() {
				if g.Match == nil {
					g.Match = row{}
				}
				g.Match["id"] = 7502
			}
		}
		return g, err
	}
	cfg.Refresh = 10 * time.Millisecond
	if err := g.register(ctx, &cfg, db, d); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.api = api
	user := session{id: "editor"}.context(ctx)
	run := func(who context.Context, doc string, vars row, ok bool) row {
		t.Helper()
		result := api.Execute(who, doc, "", vars)
		if (len(result.Errors) == 0) != ok {
			t.Fatal(result.Errors, doc)
		}
		if !ok {
			return nil
		}
		return result.Data.(row)
	}
	add := func(id, body string) string {
		t.Helper()
		data := base64.StdEncoding.EncodeToString([]byte(body))
		run(user, fmt.Sprintf(`mutation{uploadChunk(sha256:"%s",offset:0,size:%d,data:"%s")}`, digest(body), len(body), data), nil, true)
		version := digest("data:application/pdf;base64," + data)
		asset := run(user, fmt.Sprintf(`mutation{assets(insert:{id:%s,name:"page-%s",fileData:"%s"}){id fileVersion}}`, id, id, digest(body)), nil, true)
		if !reflect.DeepEqual(asset["assets"], []any{row{"id": id, "fileVersion": version}}) {
			t.Fatal(asset)
		}
		const attach = `mutation Upload($id:ID!,$v:String!){aiFileUpload(asset:$id,version:$v){id size}}`
		run(session{id: "other"}.context(ctx), attach, row{"id": id, "v": version}, false)
		run(user, attach, row{"id": id, "v": "wrong"}, false)
		ref := run(user, attach, row{"id": id, "v": version}, true)["aiFileUpload"].(row)
		token := ref["id"].(string)
		if token == "" || strings.Contains(token, "file-demo") || strings.Contains(token, "file-other") || ref["size"] != len(body) {
			t.Fatal("invalid reference")
		}
		return token
	}
	defer db.Exec("DELETE FROM app_assets WHERE id IN (7501,7502)")
	first := add("7501", pdf)
	last := add("7502", second)
	const send = `mutation Ask($ids:[ID!]!){aiChat(prompt:"read",files:$ids){runId threadId}}`
	pair := []any{last, first}
	run(session{id: "reader"}.context(ctx), send, row{"ids": pair}, false)
	run(session{id: "other"}.context(ctx), send, row{"ids": pair}, false)
	for _, ids := range [][]any{{}, {"file-demo"}, {first, "file-other"}, {first, first}, slices.Repeat([]any{last}, 11)} {
		run(user, send, row{"ids": ids}, false)
	}
	run(user, `mutation{aiChat(prompt:"read",file:"old"){runId}}`, nil, false)
	for _, state := range []string{"single", "allowed", "revoked", "partial", "replaced"} {
		checks.Store(0)
		revoke.Store(state == "revoked")
		partial.Store(state == "partial")
		if state == "replaced" {
			if _, err := db.Exec("UPDATE app_assets SET file_version='replaced' WHERE id=7501"); err != nil {
				t.Fatal(err)
			}
		}
		ids := pair
		if state == "single" {
			ids = []any{first}
		}
		turn := run(user, send, row{"ids": ids}, true)["aiChat"].(row)

		stream, err := api.Subscribe(user, `subscription Wait($id:ID!){aiEvents(runId:$id,follow:true){kind body}}`, "", row{"id": turn["runId"]})
		if err != nil {
			t.Fatal(err)
		}
		var events []any
		for res := range stream {
			if len(res.Errors) > 0 {
				t.Fatal(res.Errors)
			}
			events = append(events, res.Data.(row)["aiEvents"].([]any)...)
		}
		want := []any{row{"kind": "run", "body": "read"}}
		if state == "allowed" || state == "single" {
			want = append(want, row{"kind": "action", "body": "ok"}, row{"kind": "result", "body": "ok"})
		} else {
			want = append(want, row{"kind": "failed", "body": ""})
		}
		if !reflect.DeepEqual(events, want) || checks.Load() != 1 {
			t.Fatal(state, events, checks.Load())
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM __gql2sql_ai_events WHERE run_id="+d.Bind(1)+" AND body IN ('read','ok','')", turn["runId"]).Scan(&count); err != nil || count != len(want) {
			t.Fatal(count, err)
		}
		if _, err := db.Exec("DELETE FROM __gql2sql_ai_threads WHERE id="+d.Bind(1), turn["threadId"]); err != nil {
			t.Fatal(err)
		}
	}
	if uploads.Load() != 2 || chats.Load() != 2 {
		t.Fatal(uploads.Load(), chats.Load())
	}
}
