package gql2sql

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/golang-lru/v2"
)

// Keep repeated dashboard refreshes and subscription polls off the filesystem.
var calendarZones, _ = lru.New[string, *time.Location](128)

func clockColumn(kind string) bool { return kind != "date" && temporalColumn(kind) }

func calendarOffset(column, zone string, filter any) (string, error) {
	if zone == "UTC" {
		return "", nil
	}
	bounds, _ := filter.(map[string]any)
	parse := func(op string) (time.Time, error) {
		if bounds[op] == nil {
			return time.Time{}, nil
		}
		v, _ := bounds[op].(string)
		if len(v) == len(time.DateOnly) {
			return time.Parse(time.DateOnly, v)
		}
		return time.Parse(time.DateTime, v)
	}
	start, err := parse("gte")
	end, endErr := parse("lt")
	if err != nil || endErr != nil || bounds["lt"] != nil && end.IsZero() {
		return "", errors.New("expected UTC gte and lt dates on the bucket column")
	}
	loc, err := calendarLocation(zone)
	if err != nil {
		return "", err
	}
	return zoneOffset(column, loc, start, end)
}

// CheckCalendarRange validates inclusive local calendar dates for a saved
// report. Empty dates leave the corresponding boundaries open.
func CheckCalendarRange(zone, first, last string) error {
	loc, err := calendarLocation(zone)
	if err != nil {
		return err
	}
	var start, end time.Time
	if first != "" {
		start, err = time.ParseInLocation(time.DateOnly, first, loc)
		if err != nil {
			return err
		}
	}
	if last != "" {
		end, err = time.ParseInLocation(time.DateOnly, last, loc)
		if err != nil {
			return err
		}
		end = end.AddDate(0, 0, 1)
	}
	_, err = zoneOffset("", loc, start, end)
	return err
}

func calendarLocation(zone string) (*time.Location, error) {
	if zone == "" || zone == "Local" || len(zone) > 80 || strings.ContainsAny(zone, ".\\\x00") {
		return nil, errors.New("expected an IANA time zone")
	}
	loc, ok := calendarZones.Get(zone)
	if !ok {
		var err error
		loc, err = time.LoadLocation(zone)
		if err != nil {
			return nil, errors.New("unknown time zone")
		}
		calendarZones.Add(zone, loc)
	}
	return loc, nil
}

// Resolve transitions once per query, including on databases without timezone
// tables. Only generated UTC instants and integer seconds enter the SQL.
func zoneOffset(column string, loc *time.Location, start, end time.Time) (string, error) {
	if end.IsZero() {
		end = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if !start.Before(end) {
		return "", errors.New("timeZone requires an increasing date range")
	}
	var sql strings.Builder
	// Most rows are recent. Walk backwards from the exclusive upper bound
	// so a current offset can match before any historical rules.
	at := end.In(loc).Add(-time.Nanosecond)
	for transitions := 0; ; transitions++ {
		_, seconds := at.Zone()
		since, _ := at.ZoneBounds()
		if since.IsZero() || !since.After(start) {
			if column == "" {
				return "", nil
			}
			offset := strconv.Itoa(seconds)
			if sql.Len() == 0 {
				return offset, nil
			}
			sql.WriteString(" ELSE " + offset + " END")
			return sql.String(), nil
		}
		if since.After(at) || transitions >= 64 {
			return "", errors.New("timeZone requires a shorter date range")
		}
		if column != "" {
			if sql.Len() == 0 {
				sql.WriteString("CASE")
			}
			sql.WriteString(" WHEN " + column + " >= '" + since.UTC().Format(time.DateTime) + "' THEN " + strconv.Itoa(seconds))
		}
		at = since.Add(-time.Nanosecond)
	}
}
