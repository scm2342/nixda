package nixwire

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	var b Buffer
	b.Uint64(42)
	b.String("")
	b.String("try")
	b.String("12345678")
	b.Strings([]string{"kvm", "nixos-test"})
	r := NewReader(bytes.NewReader(b.B))
	if v, err := r.Uint64(); err != nil || v != 42 {
		t.Fatalf("Uint64 = %d, %v", v, err)
	}
	for _, want := range []string{"", "try", "12345678"} {
		if v, err := r.String(); err != nil || v != want {
			t.Fatalf("String = %q, %v; want %q", v, err, want)
		}
	}
	if v, err := r.Strings(); err != nil || !reflect.DeepEqual(v, []string{"kvm", "nixos-test"}) {
		t.Fatalf("Strings = %v, %v", v, err)
	}
	if _, err := r.Uint64(); err != io.EOF {
		t.Fatalf("at the end: %v, want EOF", err)
	}
}

func TestPadding(t *testing.T) {
	var b Buffer
	b.String("abc")
	if len(b.B) != 16 {
		t.Fatalf("len = %d, want 16", len(b.B))
	}
	b.B[12] = 1
	if _, err := NewReader(bytes.NewReader(b.B)).String(); err == nil {
		t.Fatal("non-zero padding accepted")
	}
}

func TestLimits(t *testing.T) {
	var b Buffer
	b.Uint64(MaxString + 1)
	if _, err := NewReader(bytes.NewReader(b.B)).String(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	var l Buffer
	l.Uint64(MaxList + 1)
	if _, err := NewReader(bytes.NewReader(l.B)).Strings(); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestTruncated(t *testing.T) {
	var b Buffer
	b.String("hello")
	if _, err := NewReader(bytes.NewReader(b.B[:10])).String(); err != io.ErrUnexpectedEOF {
		t.Fatalf("err = %v", err)
	}
}

func FuzzReader(f *testing.F) {
	var b Buffer
	b.String("try")
	b.Uint64(1)
	b.Strings([]string{"a", "bc"})
	f.Add(b.B)
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		for {
			if _, err := r.Strings(); err != nil {
				return
			}
		}
	})
}
