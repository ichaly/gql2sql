package quicksearch

import (
	"strconv"
	"testing"
)

func TestExact(t *testing.T) {
	for _, bits := range []int{8, 16, 24, 32, 64} {
		kind := "int" + strconv.Itoa(bits)
		bound := uint64(1) << (bits - 1)
		for _, term := range []string{strconv.FormatUint(bound-1, 10), "-" + strconv.FormatUint(bound, 10)} {
			if n, ok := Exact(kind, term); !ok || strconv.FormatInt(n.(int64), 10) != term {
				t.Fatal(kind, term)
			}
		}
		for _, term := range []string{strconv.FormatUint(bound, 10), "-" + strconv.FormatUint(bound+1, 10), "01", "+1", "-0", "1.0"} {
			if _, ok := Exact(kind, term); ok {
				t.Fatal(kind, term)
			}
		}
	}
	for _, kind := range []string{"decimal", "float32", "float64"} {
		for _, term := range []string{"-0", "NaN", "Infinity", "1e+40", "1e3", "01", "1.0", "0x10", "1e-999"} {
			if _, ok := Exact(kind, term); ok {
				t.Fatal(kind, term)
			}
		}
		if _, ok := Exact(kind, "1.25"); !ok {
			t.Fatal(kind)
		}
	}
	if _, ok := Exact("float32", "10000000000000000000000000000000000000000"); ok {
		t.Fatal("float overflow")
	}
	for _, term := range []string{"00000000-0000-4000-8000-000000000001", "0000"} {
		if _, ok := Exact("uuid", term); ok != (len(term) == 36) {
			t.Fatal(term)
		}
	}
}
