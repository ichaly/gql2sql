package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/ai"
	"github.com/minio/minio-go/v7"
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
	var revoke, partial, replace atomic.Bool
	var checks atomic.Int32
	policy := cfg.Policy
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		g, err := policy(ctx, a)
		if err == nil && a.Resource == "AppAsset" && a.Action == "get" && slices.Contains(a.Reads, "file_data") {
			checks.Add(1)
			if replace.Swap(false) {
				if _, err := db.ExecContext(ctx, "UPDATE app_assets SET file_version='replaced' WHERE id=7501"); err != nil {
					t.Error(err)
				}
			}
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
		if id == "7501" {
			vars := row{"id": id, "v": version}
			revoke.Store(true)
			run(user, attach, vars, false)
			revoke.Store(false)
			replace.Store(true)
			run(user, attach, vars, false)
			var current string
			if err := db.QueryRow("SELECT file_version FROM app_assets WHERE id=7501").Scan(&current); err != nil || current != "replaced" {
				t.Fatal(err, current)
			}
			set := func(body string) {
				t.Helper()
				if _, err := db.Exec("UPDATE app_assets SET file_version="+d.Bind(1)+",file_data="+d.Bind(2)+" WHERE id=7501", version, "data:application/pdf;base64,"+body); err != nil {
					t.Fatal(err)
				}
			}
			set(base64.StdEncoding.EncodeToString([]byte(second)))
			run(user, attach, vars, false)
			set(data)
			if uploads.Load() != 0 {
				t.Fatal("unexpected provider calls", uploads.Load())
			}
		}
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

// A real S3 client can finish reading after an asset has been replaced.
// Interrupt the GET after its first bytes, before any provider request.
func TestAIFileTransfer(t *testing.T) {
	db, d := storageDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const pdf = "%PDF-1.4\nexample\n%%EOF"
	key := digest("data:application/pdf;base64," + base64.StdEncoding.EncodeToString([]byte(pdf)))
	change := make(chan func() string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/"+key) {
			t.Error("unexpected object request")
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Length", fmt.Sprint(len(pdf)))
		w.Header().Set("Last-Modified", time.Unix(1, 0).UTC().Format(http.TimeFormat))
		io.WriteString(w, pdf[:9])
		w.(http.Flusher).Flush()
		select {
		case f := <-change:
			io.WriteString(w, f())
		default:
			t.Error("unexpected repeated read")
		}
	}))
	defer server.Close()
	client, err := minio.New(strings.TrimPrefix(server.URL, "http://"), &minio.Options{Region: "us-east-1", BucketLookup: minio.BucketLookupPath})
	if err != nil {
		t.Fatal(err)
	}
	store := &objects{client: client, bucket: "media-test"}
	if _, err = db.Exec("INSERT INTO app_assets(id,tenant_id,name,file_data,file_version,image_flag,mime_type,file_size,uploaded_by) VALUES(7503,'A','transfer.pdf',"+d.Bind(1)+","+d.Bind(2)+",0,'application/pdf',"+d.Bind(3)+",'editor')", key, key, len(pdf)); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_assets WHERE id=7503")
	var sent atomic.Int32
	g := generation{endpoint: ai.OpenAIChat, model: "test", key: "test", transport: fileTransport(func(r *http.Request) (*http.Response, error) {
		sent.Add(1)
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(body, []byte(pdf)) {
			t.Error("invalid provider data")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"file-ok"}`))}, nil
	})}
	cfg := config(d, security{}, store)
	if err = g.register(ctx, &cfg, db, d); err != nil {
		t.Fatal(err)
	}
	g.api, err = engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer g.api.Retire()
	for _, state := range []string{"short", "changed", "cancel", "replaced", "ok"} {
		req, stop := context.WithCancel(session{id: "editor"}.context(ctx))
		change <- func() string {
			switch state {
			case "short":
				return ""
			case "changed":
				return strings.Replace(pdf[9:], "example", "changed", 1)
			case "cancel":
				stop()
			case "replaced":
				if _, err := db.ExecContext(ctx, "UPDATE app_assets SET file_version='replaced' WHERE id=7503"); err != nil {
					t.Error(err)
				}
			}
			return pdf[9:]
		}
		r := g.api.Execute(req, `mutation($v:String!){aiFileUpload(asset:7503,version:$v){id size}}`, "", map[string]any{"v": key})
		stop()
		if len(change) != 0 {
			t.Fatal(state, "missing GET", r.Errors)
		}
		if state == "ok" {
			if len(r.Errors) != 0 || sent.Load() != 1 || r.Data.(map[string]any)["aiFileUpload"].(map[string]any)["size"] != len(pdf) {
				t.Fatal(state, r.Errors, sent.Load())
			}
		} else if len(r.Errors) == 0 || sent.Load() != 0 {
			t.Fatal(state, r.Errors, sent.Load())
		}
		if state == "replaced" {
			if res, err := db.Exec("UPDATE app_assets SET file_version="+d.Bind(1)+" WHERE id=7503 AND file_version='replaced'", key); err != nil {
				t.Fatal(err)
			} else if n, _ := res.RowsAffected(); n != 1 {
				t.Fatal(n)
			}
		}
	}
}
