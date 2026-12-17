package gql2sql

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	gql "github.com/gql-go/graphql"
)

type request struct {
	Query      string         `json:"query"`
	Operation  string         `json:"operationName"`
	Variables  map[string]any `json:"variables"`
	Extensions struct {
		Persisted *struct {
			Version int    `json:"version"`
			Hash    string `json:"sha256Hash"`
		} `json:"persistedQuery"`
	} `json:"extensions"`
	register *[sha256.Size]byte
}

func (my *request) decode(r io.Reader) bool {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()
	return decoder.Decode(my) == nil && decoder.Decode(new(any)) == io.EOF
}

// Resolve only the document. Variables, identity and authorization belong to this request.
func (my *Engine) resolveDocument(req *request) *gql.Result {
	p := req.Extensions.Persisted
	if p == nil {
		return nil
	}
	var key [sha256.Size]byte
	if p.Version != 1 || len(p.Hash) != hex.EncodedLen(len(key)) {
		return failure("invalid persisted query")
	}
	if _, err := hex.Decode(key[:], []byte(p.Hash)); err != nil {
		return failure("invalid persisted query hash")
	}
	if req.Query == "" {
		doc, ok := my.persisted.Get(key)
		if !ok {
			r := failure("PersistedQueryNotFound")
			r.Errors[0].Extensions = map[string]any{"code": "PERSISTED_QUERY_NOT_FOUND"}
			return r
		}
		req.Query = doc
	} else {
		if sha256.Sum256([]byte(req.Query)) != key {
			return failure("persisted query hash mismatch")
		}
		req.register = &key
	}
	return nil
}

func (my *Engine) executeRequest(ctx context.Context, req *request) *gql.Result {
	result := my.Execute(ctx, req.Query, req.Operation, req.Variables)
	my.remember(req, result)
	return result
}

func (my *Engine) remember(req *request, result *gql.Result) {
	if req.register != nil && len(result.Errors) == 0 {
		my.persisted.Add(*req.register, req.Query)
		req.register = nil
	}
}

// ServeHTTP serves queries and mutations over POST. The host authenticates
// requests and installs its trusted identity in r.Context before this handler.
func (my *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet && strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		my.serveSocket(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "application/json required", 415)
		return
	}
	var req request
	if !req.decode(http.MaxBytesReader(w, r.Body, 1<<20)) {
		http.Error(w, "invalid JSON request", 400)
		return
	}
	if result := my.resolveDocument(&req); result != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
		return
	}
	for value := range strings.SplitSeq(r.Header.Get("Accept"), ",") {
		media, _, _ := mime.ParseMediaType(strings.TrimSpace(value))
		if media == "text/event-stream" {
			my.serveStream(w, r, req)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(my.executeRequest(ctx, &req))
}

func (my *Engine) serveStream(w http.ResponseWriter, r *http.Request, req request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stream, err := my.Subscribe(ctx, req.Query, req.Operation, req.Variables)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	control := http.NewResponseController(w)
	if err := control.SetWriteDeadline(time.Time{}); err != nil {
		http.Error(w, "streaming unavailable", 503)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	for result := range stream {
		my.remember(&req, result)
		data, err := json.Marshal(result)
		if err != nil {
			return
		}
		if err := control.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "event: next\ndata: %s\n\n", data); err != nil {
			return
		}
		if err := control.Flush(); err != nil {
			return
		}
		if err := control.SetWriteDeadline(time.Time{}); err != nil {
			return
		}
	}
	if ctx.Err() == nil {
		_ = control.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(w, "event: complete\ndata: {}\n\n")
		_ = control.Flush()
	}
}
