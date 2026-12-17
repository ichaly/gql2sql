// Package querylimit shares GraphQL document budgets with the composing gateway.
package querylimit

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/gql-go/graphql/language/lexer"
	"github.com/gql-go/graphql/language/source"
)

const (
	Bytes      = 32768
	Selections = 2048
	Tokens     = 8192
)

// CheckTokens bounds token count and nesting before parsing.
func CheckTokens(doc string) error {
	_, err := Prepare(doc)
	return err
}

// Prepare fixes UTF-16 pairs only in quoted tokens. gql-go decodes each
// surrogate separately as U+FFFD. Keep the original text for cache keys.
func Prepare(doc string) (string, error) {
	var normalized strings.Builder
	start := 0
	lex := lexer.Lex(&source.Source{Body: []byte(doc), Name: "request"})
	depth := 0
	for i := 0; i < Tokens; i++ {
		tok, err := lex(0)
		if err != nil {
			return "", err
		}
		switch tok.Kind {
		case lexer.EOF:
			if start == 0 {
				return doc, nil
			}
			normalized.WriteString(doc[start:])
			return normalized.String(), nil
		case lexer.STRING:
			raw := doc[tok.Start:tok.End]
			if !strings.Contains(raw, `\u`) || !strings.ContainsRune(tok.Value, utf8.RuneError) {
				continue
			}
			// GraphQL permits literal tabs, JSON requires them escaped.
			value := jsontext.Value(strings.ReplaceAll(raw, "\t", `\t`))
			if err := value.Canonicalize(); err != nil {
				return "", errors.New("invalid Unicode escape in string")
			}
			normalized.WriteString(doc[start:tok.Start])
			normalized.Write(value)
			start = tok.End
		case lexer.BRACE_L, lexer.BRACKET_L, lexer.PAREN_L:
			depth++
			if depth > 64 {
				return "", errors.New("document nesting exceeds 64")
			}
		case lexer.BRACE_R, lexer.BRACKET_R, lexer.PAREN_R:
			depth--
			if depth < 0 {
				return "", errors.New("unmatched delimiter")
			}
		}
	}
	return "", errors.New("too many tokens")
}
