package querylimit

import "testing"

func TestStringTokens(t *testing.T) {
	const prefix = "\ufeff" + `{f(a:"中文",b:"""\uD83D\uDE00""",c:"\\uD83D\\uDE00",` + "# \\uD83D\n"
	for _, tc := range []struct{ raw, want string }{
		{`"\uD83D\uDE00"`, `"😀"`},
		{`"\uD834\uDD1E"`, `"𝄞"`},
		{`"C:\\"`, `"C:\\"`},
		{`"\\"`, `"\\"`},
		{`"\uD83D\uDE00` + "\t" + `\uD834\uDD1E"`, `"😀\t𝄞"`},
		{`"\uFFFD"`, `"�"`},
	} {
		doc := func(value string) string { return prefix + "d:" + value + ",e:" + value + ")}" }
		got, err := Prepare(doc(tc.raw))
		if err != nil || got != doc(tc.want) {
			t.Fatalf("%q: %q %v", tc.raw, got, err)
		}
	}
	for _, bad := range []string{`"\uD83D"`, `"\uDE00"`, `"\uDE00\uD83D"`, `"\uD83D\uD834"`} {
		if _, err := Prepare(prefix + "d:" + bad + ")}"); err == nil {
			t.Fatal(bad)
		}
	}
}
