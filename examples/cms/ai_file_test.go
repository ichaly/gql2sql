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
			if string(data) != pdf || err != nil || h.Filename != "attachment.pdf" || h.Header.Get("Content-Type") != "application/pdf" {
				t.Error("incorrect attachment")
			}
			fmt.Fprintf(w, `{"id":"file-demo","bytes":%d}`, len(pdf))
		case "/v1/chat/completions":
			chats.Add(1)
			var body struct{ Messages []row }
			want := []row{{"role": "user", "content": []any{row{"type": "text", "text": "read"}, row{"type": "file", "file": row{"file_id": "file-demo"}}}}}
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
	var revoke atomic.Bool
	policy := cfg.Policy
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if revoke.Load() && a.Resource == "AppAsset" && slices.Contains(a.Reads, "file_data") {
			return engine.Grant{}, unavailable
		}
		return policy(ctx, a)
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
	data := base64.StdEncoding.EncodeToString([]byte(pdf))
	run(user, fmt.Sprintf(`mutation{uploadChunk(sha256:"%s",offset:0,size:%d,data:"%s")}`, digest(pdf), len(pdf), data), nil, true)
	version := digest("data:application/pdf;base64," + data)
	asset := run(user, fmt.Sprintf(`mutation{assets(insert:{id:7501,name:"page",fileData:"%s"}){id fileVersion}}`, digest(pdf)), nil, true)
	defer db.Exec("DELETE FROM app_assets WHERE id=7501")
	if !reflect.DeepEqual(asset["assets"], []any{row{"id": "7501", "fileVersion": version}}) {
		t.Fatal(asset)
	}
	const attach = `mutation Upload($v:String!){aiFileUpload(asset:7501,version:$v){id size}}`
	run(session{id: "other"}.context(ctx), attach, row{"v": version}, false)
	run(user, attach, row{"v": "wrong"}, false)
	ref := run(user, attach, row{"v": version}, true)["aiFileUpload"].(row)
	token := ref["id"].(string)
	if token == "" || strings.Contains(token, "file-demo") || ref["size"] != len(pdf) {
		t.Fatal("invalid reference")
	}
	const send = `mutation Ask($id:ID!){aiChat(prompt:"read",file:$id){runId threadId}}`
	run(session{id: "reader"}.context(ctx), send, row{"id": token}, false)
	run(user, send, row{"id": "file-demo"}, false)
	for _, state := range []string{"allowed", "revoked", "replaced"} {
		revoke.Store(state == "revoked")
		if state == "replaced" {
			if _, err := db.Exec("UPDATE app_assets SET file_version='replaced' WHERE id=7501"); err != nil {
				t.Fatal(err)
			}
		}
		turn := run(user, send, row{"id": token}, true)["aiChat"].(row)
		defer db.Exec("DELETE FROM __gql2sql_ai_threads WHERE id="+d.Bind(1), turn["threadId"])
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
		if state == "allowed" {
			want = append(want, row{"kind": "action", "body": "ok"}, row{"kind": "result", "body": "ok"})
		} else {
			want = append(want, row{"kind": "failed", "body": ""})
		}
		if !reflect.DeepEqual(events, want) {
			t.Fatal(events)
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM __gql2sql_ai_events WHERE run_id="+d.Bind(1)+" AND body IN ('read','ok','')", turn["runId"]).Scan(&count); err != nil || count != len(want) {
			t.Fatal(count, err)
		}
	}
	if uploads.Load() != 1 || chats.Load() != 1 {
		t.Fatal(uploads.Load(), chats.Load())
	}
}
