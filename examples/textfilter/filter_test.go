package textfilter

import (
	"strings"
	"testing"
)

func TestCompile(t *testing.T) {
	match, err := Compile(`{"or":[{"eq":"ok"},{"and":[{"startsWith":"x"},{"endsWith":"y"},{"not":{"contains":"!"}}]},{"regex":"a|ab"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for s, want := range map[string]bool{"ok": true, "xy": true, "x!y": false, "a": true, "ab": true, "abx": false, "za": false, "x": false, "y": false, "": false} {
		if match(s) != want {
			t.Error(s)
		}
	}
	empty, err := Compile(`{"regex":"a*"}`)
	if err != nil || !empty("") || empty("ab") {
		t.Fatal("empty match", err)
	}
	deep := func(n int) string { return strings.Repeat(`{"not":`, n) + `{"eq":"a"}` + strings.Repeat("}", n) }
	wide := func(n int) string { return `{"or":[` + strings.Repeat(`{"eq":"x"},`, n-1) + `{"eq":"a"}]}` }
	for _, raw := range []string{"{}", deep(7), wide(63)} {
		if _, err := Compile(raw); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{`{"in":[]}`, `{"in":["a",null]}`, `{"in":[""]}`, `{"in":"a"}`, `{"iContains":1}`, "null", "[]", `{"eq":"a","eq":"b"}`, `{"eq":"a","regex":"b"}`, `{"unknown":"x"}`, `{"and":[]}`, `{"not":{}}`, `{"or":[{"eq":"a"},{"regex":"["}]}`, `{"regex":"x)|y|(?:z"}`, `{"startsWith":null}`, `{"not":true}`, `{"contains":""}`, deep(8), wide(64), strings.Repeat(" ", 4095) + "{}"} {
		if _, err := Compile(raw); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestMembershipAndCase(t *testing.T) {
	match, err := Compile(`{"and":[{"iStartsWith":"Ä"},{"iContains":"中文X"},{"iEndsWith":".ORG"},{"not":{"in":["ä中文x.org","Ä中文X.org"]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	for s, want := range map[string]bool{"Ä中文x.ORG": true, "ä中文x.org": false, "Ä中文X.org": false, "a中文X.org": false, "Ä中文q.org": false, "Ä中文x.org.": false} {
		if match(s) != want {
			t.Error(s)
		}
	}
}

func BenchmarkMatch(b *testing.B) {
	for _, tc := range []struct{ name, rule string }{
		{"in", `{"in":["author@example.net","other@example.org"]}`},
		{"fold", `{"iEndsWith":"@EXAMPLE.NET"}`},
		{"group", `{"and":[{"or":[{"endsWith":"@example.org"},{"endsWith":"@example.net"}]},{"not":{"startsWith":"test-"}}]}`},
		{"regex", `{"regex":"[^@]+@example[.]net"}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			match, err := Compile(tc.rule)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if !match("author@example.net") {
					b.Fatal("unexpected mismatch")
				}
			}
		})
	}
}
