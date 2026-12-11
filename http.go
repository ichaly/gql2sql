package gql2sql

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

type request struct {
	Query     string         `json:"query"`
	Operation string         `json:"operationName"`
	Variables map[string]any `json:"variables"`
}

func (my *request) decode(r io.Reader) bool {
	decoder := json.NewDecoder(r)
	decoder.UseNumber()
	return decoder.Decode(my) == nil && decoder.Decode(new(any)) == io.EOF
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
	result := my.Execute(ctx, req.Query, req.Operation, req.Variables)
	_ = json.NewEncoder(w).Encode(result)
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
