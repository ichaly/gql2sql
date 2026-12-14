package gql2sql

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const cursorPrefix = "g2."

type pageCursor struct {
	fields []string
	scope  []byte
}

func (my *Engine) pageCursor(table string, fields, directions []string, where any, grant Grant) (*pageCursor, error) {
	payload, err := json.Marshal([]any{table, fields, directions, where, grant})
	if err != nil {
		return nil, errors.New("invalid cursor scope")
	}
	mac := hmac.New(sha256.New, my.cursorKey[:])
	mac.Write(payload)
	return &pageCursor{fields, mac.Sum(nil)}, nil
}

func (my *pageCursor) sign(data []byte) []byte {
	mac := hmac.New(sha256.New, my.scope)
	mac.Write(data)
	return mac.Sum(nil)
}

// Values must be readable by the caller. Signatures protect integrity, not secrecy.
func (my *pageCursor) fill(rows []map[string]any) error {
	values := make([]*string, len(my.fields))
	for _, row := range rows {
		for i, f := range my.fields {
			values[i] = nil
			if v := row[f]; v != nil {
				s := fmt.Sprint(v)
				values[i] = &s
			}
		}
		data, err := json.Marshal(values)
		if err != nil || len(data) > 8192 {
			return errors.New("cursor values too large")
		}
		row["cursor"] = cursorPrefix + base64.RawURLEncoding.EncodeToString(append(my.sign(data), data...))
	}
	return nil
}

// A strict lexicographic comparison. Bind in textual order for positional drivers.
func (my *pageCursor) seek(c *tableCompiler, encoded string, dirs []string, col func(string) string) (string, error) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	var values []*string
	if err != nil || len(raw) <= sha256.Size || !hmac.Equal(raw[:sha256.Size], my.sign(raw[sha256.Size:])) || json.Unmarshal(raw[sha256.Size:], &values) != nil || len(values) != len(my.fields) {
		return "", errors.New("invalid or out-of-scope cursor")
	}
	high := false
	if d, ok := c.dialect.(interface{ NullsHigh() bool }); ok {
		high = d.NullsHigh()
	}
	var sql strings.Builder
	for i, v := range values {
		x := col(my.fields[i])
		desc := dirs[i] == "DESC"
		nullFirst := desc == high
		sql.WriteString("(")
		if v == nil {
			if nullFirst {
				sql.WriteString(x + " IS NOT NULL")
			} else {
				sql.WriteString("1=0")
			}
		} else {
			op := ">"
			if desc {
				op = "<"
			}
			sql.WriteString(x + op + c.bind(*v))
			if !nullFirst {
				sql.WriteString(" OR " + x + " IS NULL")
			}
		}
		if i+1 < len(values) {
			sql.WriteString(" OR " + x)
			if v == nil {
				sql.WriteString(" IS NULL")
			} else {
				sql.WriteString("=" + c.bind(*v))
			}
			sql.WriteString(" AND ")
		}
	}
	return sql.String() + strings.Repeat(")", len(values)), nil
}
