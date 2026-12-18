package watch

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Absence uses a zero window to disable reminders. Enabled windows are
// bounded to one minute through thirty days, with millisecond precision.
type Absence struct {
	Window time.Duration
	Repeat bool
}

var errWindow = errors.New("invalid absence window")

func (my Absence) normalized() Absence {
	if my.Window <= 0 {
		return Absence{}
	}
	my.Window = min(30*24*time.Hour, max(time.Minute, my.Window.Truncate(time.Millisecond)))
	return my
}

// NextAbsence returns zero when disarmed. Use the start of uninterrupted
// observation so that downtime never contributes to the silence interval.
func (my Position) NextAbsence(start time.Time, cfg Absence) time.Time {
	cfg = cfg.normalized()
	if start.IsZero() || cfg.Window == 0 || my.failures != 0 || my.absent != 0 && !cfg.Repeat {
		return time.Time{}
	}
	return time.UnixMilli(max(start.UnixMilli(), my.lastData, my.absent)).Add(cfg.Window)
}

// CheckAbsence enqueues a due reminder without advancing the data cursor.
func (my Position) CheckAbsence(ctx context.Context, start, now time.Time, cfg Absence) (Position, bool, error) {
	if my.inbox == nil {
		return my, false, ErrStale
	}
	if cfg.Window < 0 {
		return my, false, errWindow
	}
	due := my.NextAbsence(start, cfg)
	if due.IsZero() || now.Before(due) {
		return my, false, nil
	}
	raw, err := json.Marshal(map[string]any{"kind": "absence", "watchId": my.id, "silentSince": max(start.UnixMilli(), my.lastData), "detectedAt": now.UnixMilli(), "fireCount": my.count + 1, "windowMs": cfg.normalized().Window.Milliseconds(), "repeat": cfg.Repeat})
	if err != nil {
		return my, false, err
	}
	return my.record(ctx, raw, digestHex(raw), Frame{}, now.UnixMilli(), true)
}
