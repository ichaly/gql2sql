package console

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// Only server-defined operation names, committed revisions and counts belong
// here. Neither a document nor an error message may enter the event stream.
type configEvent struct {
	Operation   string
	CreatedAt   string
	Revision    *string
	ChangeCount int
	ErrorCount  int
}

type configEvents struct {
	mu     sync.Mutex
	recent []configEvent
}

func (my *configEvents) add(event configEvent) {
	my.mu.Lock()
	defer my.mu.Unlock()
	event.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if len(my.recent) == 100 {
		my.recent = my.recent[1:]
	}
	my.recent = append(my.recent, event)
}

func (my *configEvents) latest(limit int) []configEvent {
	my.mu.Lock()
	defer my.mu.Unlock()
	rows := slices.Clone(my.recent[max(0, len(my.recent)-limit):])
	slices.Reverse(rows)
	return rows
}

// Compare the top-level options against the loaded revision without retaining
// another copy of the configuration. Inputs are encoded by encoding/json.
type optionHashes map[string][sha256.Size]byte

func options(data []byte) (optionHashes, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	hashes := make(optionHashes, len(fields))
	for key, raw := range fields {
		hashes[key] = sha256.Sum256(raw)
	}
	return hashes, nil
}

func (my optionHashes) changes(next optionHashes) int {
	n := len(my)
	for key, value := range next {
		if old, ok := my[key]; !ok {
			n++
		} else if old == value {
			n--
		}
	}
	return n
}
