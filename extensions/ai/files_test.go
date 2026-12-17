package ai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/ai"
)

type uploadTransport func(*http.Request) (*http.Response, error)

func (my uploadTransport) RoundTrip(req *http.Request) (*http.Response, error) { return my(req) }

func TestFiles(t *testing.T) {
	const name = "说明.txt"
	const text = "demo"
	const google = "https://generativelanguage.googleapis.com"
	for _, provider := range []string{"openai", "anthropic", "google"} {
		t.Run(provider, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := calls.Add(1)
				if r.Method != "POST" || r.ContentLength <= 0 {
					t.Error("request framing")
				}
				h := r.Header
				if provider == "google" {
					data, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					if call == 1 {
						if r.URL.Path != "/upload/v1beta/files" || h.Get("X-Goog-Upload-Command") != "start" || h.Get("X-Goog-Upload-Protocol") != "resumable" || h.Get("X-Goog-Api-Key") != "test" || h.Get("X-Goog-Upload-Header-Content-Length") != "4" || h.Get("X-Goog-Upload-Header-Content-Type") != "text/plain" || string(data) != `{"file":{"display_name":"说明.txt"}}` {
							t.Error("invalid upload start")
						}
						w.Header().Set("X-Goog-Upload-URL", google+"/upload/v1beta/files?part=1")
						return
					}
					if call != 2 || r.URL.Query().Get("part") != "1" || h.Get("X-Goog-Upload-Command") != "upload, finalize" || h.Get("X-Goog-Upload-Offset") != "0" || h.Get("X-Goog-Api-Key") != "" || string(data) != text {
						t.Error("invalid upload body")
					}
					fmt.Fprintf(w, `{"file":{"uri":"%s/v1beta/files/ref","sizeBytes":"4","expirationTime":"2099-12-31T00:00:00Z"}}`, google)
					return
				}
				if r.URL.Path != "/v1/files" || call != 1 {
					t.Error("upload path")
				}
				f, part, err := r.FormFile("file")
				if err != nil {
					t.Error(err)
					return
				}
				defer f.Close()
				data, err := io.ReadAll(f)
				if err != nil || string(data) != text || part.Filename != name || part.Header.Get("Content-Type") != "text/plain" {
					t.Error("multipart data")
				}
				if provider == "openai" {
					if r.FormValue("purpose") != "user_data" || h.Get("Authorization") != "Bearer test" {
						t.Error("openai metadata")
					}
					fmt.Fprint(w, `{"id":"ref","bytes":4}`)
				} else {
					if r.FormValue("purpose") != "" || h.Get("X-Api-Key") != "test" || h.Get("Anthropic-Version") != "2023-06-01" || h.Get("Anthropic-Beta") != "files-api-2025-04-14" {
						t.Error("anthropic metadata")
					}
					fmt.Fprint(w, `{"id":"ref","size_bytes":4,"filename":"remote.txt","mime_type":"text/plain"}`)
				}
			}))
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := uploadTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Scheme != "https" || req.URL.Host != map[string]string{"openai": "api.openai.com", "anthropic": "api.anthropic.com", "google": "generativelanguage.googleapis.com"}[provider] {
					t.Error("unexpected destination")
				}
				req = req.Clone(req.Context())
				req.URL.Host = u.Host
				return srv.Client().Transport.RoundTrip(req)
			})
			got, err := (ai.Files{Provider: provider, Key: "test", Transport: transport}).Upload(t.Context(), name, "text/plain", []byte(text))
			want := ai.FileRef{Provider: provider, ID: "ref", Name: name, MediaType: "text/plain", Size: 4}
			if provider == "anthropic" {
				want.Name = "remote.txt"
			}
			if provider == "google" {
				want.ID = google + "/v1beta/files/ref"
				want.ExpiresAt = time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)
			}
			if err != nil || got != want {
				t.Fatal(got, err)
			}
		})
	}
}

func TestFileLimits(t *testing.T) {
	calls := 0
	var response string
	files := ai.Files{Key: "test", Provider: "openai", Transport: uploadTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		h := http.Header{}
		h.Set("X-Goog-Upload-URL", "https://other.invalid/upload/files")
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
	upload := func(ctx context.Context, name, mime string, size int) error {
		_, err := files.Upload(ctx, name, mime, make([]byte, size))
		return err
	}
	ctx := t.Context()
	for _, bad := range []struct {
		name, media string
		size        int
	}{{"a", "text/plain", 0}, {"a", "text/plain", ai.MaxFileBytes + 1}, {"a", "text/html", 1}, {"..\\b", "text/plain", 1}, {"a\nb", "text/plain", 1}} {
		if upload(ctx, bad.name, bad.media, bad.size) == nil {
			t.Fatal("invalid file accepted")
		}
	}
	files.Provider = "openai-compatible"
	if upload(ctx, "a", "text/plain", 1) == nil || calls != 0 {
		t.Fatal(calls)
	}
	files.Provider = "openai"
	for _, s := range []string{`{}`, `{"id":" "}`, `{"id":"files/other"}`, `{"id":"x","bytes":2}`, `{"id":"one","id":"two"}`, `{"id":"x"}` + strings.Repeat(" ", 65536)} {
		response = s
		if upload(ctx, "a", "text/plain", 1) == nil {
			t.Fatal("invalid receipt")
		}
	}
	response = `{"id":"ok"}`
	for _, media := range []string{"image/jpeg", "image/png", "image/gif", "image/webp", "application/pdf", "text/plain", "audio/mpeg", "audio/wav", "video/mp4"} {
		if err := upload(ctx, "a", media, 1); err != nil {
			t.Fatal(media, err)
		}
	}
	if err := upload(ctx, "a", "text/plain", ai.MaxFileBytes); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := upload(cancelled, "a", "text/plain", 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	files.Provider = "google"
	before := calls
	if upload(ctx, "a", "text/plain", 1) == nil || calls != before+1 {
		t.Fatal(calls)
	}
}

func BenchmarkFileUpload(b *testing.B) {
	for _, size := range []int{1024, 8 << 20} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			data := make([]byte, size)
			files := ai.Files{Provider: "openai", Key: "test", Transport: uploadTransport(func(r *http.Request) (*http.Response, error) {
				n, err := io.Copy(io.Discard, r.Body)
				if err != nil || n != r.ContentLength || n <= int64(size) {
					b.Fatal(n, err)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"ref"}`))}, nil
			})}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := files.Upload(b.Context(), "summary.pdf", "application/pdf", data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestRecheckFile(t *testing.T) {
	var checks, calls int
	revoked := errors.New("revoked")
	req := ai.Request{Model: "test", Key: "test", Prompt: "read", Tokens: 256, Endpoint: ai.OpenAIChat,
		Context: func(context.Context) (any, error) { return obj{"n": 1}, nil },
		FileIDs: func(context.Context) ([]string, error) {
			checks++
			if checks == 2 {
				return nil, revoked
			}
			return []string{"file-second", "file-example"}, nil
		},
		Tools: []ai.Tool{{Name: "lookup", Description: "lookup", InputSchema: input, Approval: "always", Execute: func(context.Context, ai.Call) (string, error) { return "ok", nil }}},
		Transport: uploadTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			var data struct{ Messages []obj }
			want := []obj{{"role": "user", "content": []any{obj{"type": "text", "text": `{"prompt":"read","context":{"n":1}}`}, obj{"type": "file", "file": obj{"file_id": "file-second"}}, obj{"type": "file", "file": obj{"file_id": "file-example"}}}}}
			if json.NewDecoder(r.Body).Decode(&data) != nil || !reflect.DeepEqual(data.Messages, want) {
				t.Error(data.Messages)
			}
			w := httptest.NewRecorder()
			w.Header().Set("Content-Type", "text/event-stream")
			delta(w, "tool_calls", part(0, "a", "lookup", `{"n":1}`))
			fmt.Fprint(w, "data: [DONE]\n\n")
			return w.Result(), nil
		})}
	task, err := req.Prepare(nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if result, err := task.Run(ctx, func(string) error { return nil }); result != "" || !errors.Is(err, revoked) || checks != 2 || calls != 1 {
		t.Fatal(result, err, checks, calls)
	}
	req.Endpoint = "https://example.invalid"
	if req.Validate() == nil {
		t.Fatal("unexpected provider")
	}
}

func TestFileRedirect(t *testing.T) {
	calls := 0
	files := ai.Files{Key: "test", Provider: "openai", Transport: uploadTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 303, Header: http.Header{"Location": {"https://example.invalid/new"}}, Body: http.NoBody}, nil
	})}
	if _, err := files.Upload(t.Context(), "a", "text/plain", []byte("test")); err == nil || calls != 1 {
		t.Fatal(calls, err)
	}
}

func TestFileReferences(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ids := make([]string, ai.MaxAttachments+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("file-%d", i)
	}
	for _, refs := range [][]string{nil, {"file-a", "file-a"}, {"file-a", "!"}, ids, ids[:ai.MaxAttachments], ids[:1]} {
		good := len(refs) == 1 || len(refs) == ai.MaxAttachments
		calls := 0
		req := ai.Request{Model: "test", Key: "test", Endpoint: ai.OpenAIChat, Prompt: "read", Tokens: 256,
			FileIDs: func(context.Context) ([]string, error) { return refs, nil },
			Transport: uploadTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				var data struct {
					Messages []struct {
						Content []struct {
							File struct {
								ID string `json:"file_id"`
							}
						}
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&data); err != nil || len(data.Messages) != 1 || len(data.Messages[0].Content) != 1+len(refs) {
					t.Fatal(err, data)
				}
				for i, id := range refs {
					if data.Messages[0].Content[i+1].File.ID != id {
						t.Fatal(i, id)
					}
				}
				w := httptest.NewRecorder()
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				return w.Result(), nil
			})}
		task, err := req.Prepare(nil)
		if err != nil {
			t.Fatal(err)
		}
		result, err := task.Run(ctx, func(string) error { return nil })
		if good && (result != "ok" || err != nil || calls != 1) || !good && (err == nil || calls != 0 || result != "") {
			t.Fatal(refs, result, err, calls)
		}
	}
}
