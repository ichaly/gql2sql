package gql2sql

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/tink-crypto/tink-go/v2/daead/subtle"
)

const cursorPrefix = "g2."

// Invert both the comparison and NULL placement for an index scan backwards.
var reverseDirection = map[string]string{
	"ASC": "DESC", "DESC": "ASC",
	"ASC NULLS FIRST": "DESC NULLS LAST", "DESC NULLS LAST": "ASC NULLS FIRST",
	"ASC NULLS LAST": "DESC NULLS FIRST", "DESC NULLS FIRST": "ASC NULLS LAST",
}

// Filter traversal is deterministic. Only the joins that determine membership
// in this list belong in its cursor, never unrelated projected child lists.
type cursorGrants []Grant

func (my *cursorGrants) add(g Grant) {
	if my != nil {
		*my = append(*my, g)
	}
}

// Cursor binds a pagination position to the caller and ordered result set.
type Cursor struct {
	scope  [sha256.Size]byte
	cipher *subtle.AESSIV
}

// CursorFactory creates a per-request cursor. The scope must identify all
// visibility constraints, filters and sort keys, excluding page boundaries.
type CursorFactory func(scope any) (*Cursor, error)

// Cursors reserves a namespace for an extension's list field.
func (my *Schema) Cursors(field string) CursorFactory {
	cipher := my.engine.cursors
	return func(scope any) (*Cursor, error) {
		c, err := newCursor(cipher, []any{cursorPrefix, "extension", field, scope})
		if err != nil {
			return nil, err
		}
		return &c, nil
	}
}

type pageCursor struct {
	Cursor
	fields   []string
	lastOnly bool
}

func (my *Engine) pageCursor(table string, fields, directions []string, where any, grant Grant) (*pageCursor, error) {
	c, err := newCursor(my.cursors, []any{cursorPrefix, table, fields, directions, where, grant})
	if err != nil {
		return nil, err
	}
	return &pageCursor{fields: fields, Cursor: c}, nil
}

func newCursor(cipher *subtle.AESSIV, scope any) (Cursor, error) {
	payload, err := json.Marshal(scope)
	if err != nil {
		return Cursor{}, errors.New("invalid cursor scope")
	}
	return Cursor{scope: sha256.Sum256(payload), cipher: cipher}, nil
}

// Stable ciphertext keeps identical subscription snapshots byte-for-byte equal.
func (my *pageCursor) fill(rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	if my.lastOnly {
		rows = rows[len(rows)-1:]
	}
	values := make([]*string, len(my.fields))
	text := make([]string, len(my.fields))
	for _, row := range rows {
		for i, f := range my.fields {
			values[i] = nil
			if v := row[f]; v != nil {
				text[i] = loaderKey(v)
				values[i] = &text[i]
			}
		}
		token, err := my.encode(values)
		if err != nil {
			return err
		}
		row["cursor"] = token
	}
	return nil
}

// Encode stores ordered scalar values including the unique tie-breaker.
func (my *Cursor) Encode(values []any) (string, error) { return my.encode(values) }

func (my *Cursor) encode(values any) (string, error) {
	data, err := json.Marshal(values)
	if err != nil || len(data) > 8192 {
		return "", errors.New("cursor values too large")
	}
	token, err := my.cipher.EncryptDeterministically(data, my.scope[:])
	if err != nil {
		return "", errors.New("cannot encode cursor")
	}
	return cursorPrefix + base64.RawURLEncoding.EncodeToString(token), nil
}

func (my *tableCompiler) keyBoundary(column string, value any, backward bool) string {
	op := ">"
	if backward {
		op = "<"
	}
	return column + op + my.bind(value)
}

// Decode verifies the scope and arity. JSON numbers decode as float64.
func (my *Cursor) Decode(token string, size int) ([]any, error) {
	encoded, ok := strings.CutPrefix(token, cursorPrefix)
	if !ok || len(encoded) > 11000 {
		return nil, errors.New("invalid cursor encoding")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || strings.ContainsAny(encoded, "\r\n") {
		return nil, errors.New("invalid cursor encoding")
	}
	data, err := my.cipher.DecryptDeterministically(raw, my.scope[:])
	var values []any
	if err != nil || json.Unmarshal(data, &values) != nil || len(values) != size {
		return nil, errors.New("invalid or out-of-scope cursor")
	}
	return values, nil
}

// A partial boundary keeps the entire partition containing the cursor.
// Bind in textual order for positional drivers.
func (my *tableCompiler) seek(values []any, dirs []string, col func(int) (string, bool), inclusive bool) string {
	if inclusive && len(values) > 1 {
		if d, ok := my.dialect.(catalog.PartitionSeek); ok {
			desc := strings.HasPrefix(dirs[0], "DESC")
			columns := make([]string, 0, len(values))
			for i, v := range values {
				x, required := col(i)
				if !required || v == nil || strings.HasPrefix(dirs[i], "DESC") != desc {
					break
				}
				columns = append(columns, x)
			}
			if len(columns) == len(values) {
				params := make([]string, len(values))
				for i, v := range values {
					params[i] = my.bind(v)
				}
				return d.PartitionSeek(columns, params, desc)
			}
		}
	}
	high := false
	if d, ok := my.dialect.(interface{ NullsHigh() bool }); ok {
		high = d.NullsHigh()
	}
	var sql strings.Builder
	for i, v := range values {
		x, required := col(i)
		dir, position, explicit := strings.Cut(dirs[i], " NULLS ")
		desc := dir == "DESC"
		nullFirst := desc == high
		if explicit {
			nullFirst = position == "FIRST"
		}
		sql.WriteString("(")
		equal := inclusive && i == len(values)-1
		if v == nil {
			if equal && nullFirst {
				sql.WriteString("1=1")
			} else if equal {
				sql.WriteString(x + " IS NULL")
			} else if nullFirst {
				sql.WriteString(x + " IS NOT NULL")
			} else {
				sql.WriteString("1=0")
			}
		} else {
			op := ">"
			if desc {
				op = "<"
			}
			if equal {
				op += "="
			}
			sql.WriteString(x + op + my.bind(v))
			if !nullFirst && !required {
				sql.WriteString(" OR " + x + " IS NULL")
			}
		}
		if i+1 < len(values) {
			sql.WriteString(" OR " + x)
			if v == nil {
				sql.WriteString(" IS NULL")
			} else {
				sql.WriteString("=" + my.bind(v))
			}
			sql.WriteString(" AND ")
		}
	}
	return sql.String() + strings.Repeat(")", len(values))
}
