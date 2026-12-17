package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestArchiveNames(t *testing.T) {
	names := archiveNames{}
	for _, tc := range []struct {
		parent     int64
		name, want string
	}{
		{1, "/a/b/", "ab"},
		{1, "ab (1)", "ab (1)"},
		{1, "AB", "AB (2)"},
		{1, "ab", "ab (3)"},
		{2, "ab", "ab"},
		{1, "e\u0301", "é"},
		{1, "É", "É (1)"},
		{1, "../", "42"},
		{1, "NUL.txt", "42 (1)"},
		{1, "\x00\u202e", "42 (2)"},
		{1, "Lpt1", "42 (3)"},
	} {
		if got := names.add(archiveEntry{tc.parent, archiveName(42, tc.name)}); got != tc.want {
			t.Errorf("parent %d, %q: got %q, want %q", tc.parent, tc.name, got, tc.want)
		}
	}
	name := archiveName(43, "abc"+strings.Repeat("🌳", 100)) + ".docx"
	for range maxEntries {
		if entry := names.add(archiveEntry{2, name}); len(entry) > 255 || !utf8.ValidString(entry) {
			t.Fatal("invalid ZIP segment", entry)
		}
	}
}
