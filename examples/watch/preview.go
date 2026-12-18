package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

const maxSamples = 20

// FlowPreview evaluates the resolved immutable flow without sending actions.
// Run must authorize historical data as owner, use the supplied hash and
// return notify, digest or discard. It runs inside the review transaction.
type FlowPreview struct {
	Resolve ResolveAction
	Sample  *gql.InputObject
	Run     func(ctx context.Context, owner, id, hash string, sample map[string]any) (string, error)
}

type preview struct {
	Hash    string `json:"flowHash"`
	Status  string `json:"status"`
	At      int64  `json:"previewedAt"`
	Samples int    `json:"sampleCount"`
	Notify  int    `json:"notifyCount"`
	Digest  int    `json:"digestCount"`
	Discard int    `json:"discardCount"`
}

func (my *Inbox) history(ctx context.Context, r engine.Runner, owner, id string, limit int) ([]any, error) {
	rows, err := r.QueryContext(ctx, my.samples, owner, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	samples := make([]any, 0, limit)
	for rows.Next() {
		var o, k string
		var raw []byte
		if err := rows.Scan(&o, &k, &raw); err != nil {
			return nil, err
		}
		if o != owner || k != id {
			return nil, ErrStale
		}
		var sample map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&sample); err != nil {
			return nil, err
		}
		samples = append(samples, sample)
	}
	return samples, rows.Err()
}

func validPreview(stored, hash string) bool {
	var p preview
	return json.Unmarshal([]byte(stored), &p) == nil && p.Status == "ok" && p.Hash == hash && p.At > 0 &&
		p.Samples > 0 && p.Samples <= maxSamples && p.Notify >= 0 && p.Digest >= 0 && p.Discard >= 0 &&
		p.Notify <= p.Samples && p.Digest <= p.Samples && p.Discard == p.Samples-p.Notify-p.Digest
}

func (my *Inbox) evaluate(ctx context.Context, r engine.Runner, flow *FlowPreview, owner, id, hash, stored string, args map[string]any) (string, bool, error) {
	samples, provided := args["samples"].([]any)
	limit, limited := args["eventLimit"].(int)
	if args["decision"] == "approve" && !provided && !limited && validPreview(stored, hash) {
		return stored, true, nil
	}
	if !limited {
		limit = maxSamples
	}
	if limit < 1 || limit > maxSamples || provided && limited || len(samples) > maxSamples || flow.Run == nil {
		return "", false, errors.New("invalid preview options")
	}
	if !provided {
		var err error
		samples, err = my.history(ctx, r, owner, id, limit)
		if err != nil {
			return "", false, err
		}
	}
	if len(samples) == 0 {
		return "", false, errors.New("preview requires samples or prior events")
	}
	p := preview{Hash: hash, At: time.Now().UnixMilli(), Status: "ok", Samples: len(samples)}
	for _, s := range samples {
		sample, ok := s.(map[string]any)
		if !ok || sample == nil {
			return "", false, errors.New("invalid preview sample")
		}
		verdict, err := flow.Run(ctx, owner, id, hash, sample)
		if err != nil {
			if ctx.Err() != nil {
				return "", false, ctx.Err()
			}
			p.Status = "failed"
			break
		}
		switch verdict {
		case "notify":
			p.Notify++
		case "digest":
			p.Digest++
		case "discard":
			p.Discard++
		default:
			return "", false, errors.New("invalid flow verdict")
		}
	}
	data, err := json.Marshal(p)
	return string(data), p.Status == "ok", err
}
