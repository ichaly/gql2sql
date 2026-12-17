package gql2sql

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gql-go/graphql/language/ast"
)

const wsProtocol = "graphql-transport-ws"

type wsMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func (my *Engine) serveSocket(w http.ResponseWriter, r *http.Request) {
	if !slices.ContainsFunc(strings.Split(r.Header.Get("Sec-WebSocket-Protocol"), ","), func(s string) bool { return strings.TrimSpace(s) == wsProtocol }) {
		http.Error(w, "graphql-transport-ws required", http.StatusBadRequest)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wsProtocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	write := func(id, kind string, payload any) bool {
		var data json.RawMessage
		if payload != nil {
			encoded, err := json.Marshal(payload)
			if err != nil {
				return false
			}
			data = encoded
		}
		send, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if wsjson.Write(send, conn, wsMessage{id, kind, data}) != nil {
			stop()
			return false
		}
		return true
	}
	type operationState struct{ cancel context.CancelFunc }
	var mu sync.Mutex
	active := map[string]*operationState{}
	initialized := false
	timer := time.AfterFunc(5*time.Second, func() { conn.Close(4408, "Connection initialisation timeout") })
	defer timer.Stop()
	for ctx.Err() == nil {
		var msg wsMessage
		if err := wsjson.Read(ctx, conn, &msg); err != nil {
			return
		}
		switch msg.Type {
		case "connection_init":
			if initialized {
				conn.Close(4429, "Too many initialisation requests")
				return
			}
			timer.Stop()
			initialized = true
			if !write("", "connection_ack", nil) {
				return
			}
		case "ping":
			if !write("", "pong", msg.Payload) {
				return
			}
		case "pong":
		case "complete":
			if msg.ID == "" {
				conn.Close(4400, "Missing operation ID")
				return
			}
			mu.Lock()
			if state := active[msg.ID]; state != nil {
				state.cancel()
				delete(active, msg.ID)
			}
			mu.Unlock()
		case "subscribe":
			if !initialized {
				conn.Close(4401, "Unauthorized")
				return
			}
			var req request
			if msg.ID == "" || !req.decode(bytes.NewReader(msg.Payload)) || req.Query == "" && req.Operation == "" && req.Extensions.Persisted == nil {
				conn.Close(4400, "Invalid operation")
				return
			}
			mu.Lock()
			if active[msg.ID] != nil {
				mu.Unlock()
				conn.Close(4409, "Duplicate operation ID")
				return
			}
			if len(active) >= cap(my.streams) {
				mu.Unlock()
				write(msg.ID, "error", failure("operation capacity reached").Errors)
				continue
			}
			opctx, cancel := context.WithCancel(ctx)
			state := &operationState{cancel}
			active[msg.ID] = state
			mu.Unlock()
			go func(id string) {
				defer cancel()
				send := func(kind string, payload any) bool {
					mu.Lock()
					defer mu.Unlock()
					if active[id] != state || opctx.Err() != nil {
						return false
					}
					if kind == "error" || kind == "complete" {
						delete(active, id)
					}
					return write(id, kind, payload)
				}
				if my.lifetime.Err() != nil {
					send("error", failure(retiredMessage).Errors)
					return
				}
				if result := my.resolveDocument(&req); result != nil {
					send("error", result.Errors)
					return
				}
				req.Query = my.document(req.Query, req.Operation)
				if len(my.documents) > 0 && !my.managed && !my.documents[req.Query] {
					send("error", failure("unregistered document").Errors)
					return
				}
				doc, errs := my.prepare(req.Query)
				if len(errs) > 0 {
					send("error", errs)
					return
				}
				op, err := operation(doc, req.Operation)
				if err != nil {
					send("error", failure(err.Error()).Errors)
					return
				}
				if op.Operation == ast.OperationTypeSubscription {
					stream, err := my.Subscribe(opctx, req.Query, req.Operation, req.Variables)
					if err != nil {
						send("error", failure(err.Error()).Errors)
						return
					}
					for result := range stream {
						my.remember(&req, result)
						if !send("next", result) {
							return
						}
					}
				} else {
					run, done := context.WithTimeout(opctx, 15*time.Second)
					defer done()
					if !send("next", my.executeRequest(run, &req)) {
						return
					}
				}
				send("complete", nil)
			}(msg.ID)
		default:
			conn.Close(4400, "Invalid message type")
			return
		}
	}
}
