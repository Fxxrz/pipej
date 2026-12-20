package jsonl

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestStrictJSON(t *testing.T) {
	for _, raw := range []string{
		`{"a":1,"\u0061":2}`, `{"a":[{"x":1,"x":2}]}`, `{}` + `{}`,
		`{"a":NaN}`, `{"a":1e9999}`, `{"a":1e-9999}`, `{"a":"\ud800x"}`, `{"\udc00":0}`,
		`{"a":"` + string([]byte{0xc3}) + `"}`, `[{}]`, `{"a":[1,]}`, `{"a":1`,
		`{"a":` + strings.Repeat("[", 30) + "0" + strings.Repeat("]", 30) + "}",
		`{"a":[` + strings.Repeat("0,", maxNodes) + "0]}",
	} {
		if _, err := Object([]byte(raw)); err == nil {
			t.Fatalf("accepted invalid JSON, prefix %.30q", raw)
		}
	}
	for _, raw := range []string{`{"a":"\ud83c\udf31"}`, `{"a":"\\udc00"}`, `{"a":"ä","b":0e-9999}`} {
		if _, err := Object([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLargeAndPartialRows(t *testing.T) {
	large := `{"sample":{"extra":"` + strings.Repeat(`\u00b5`, (6<<20)/6) + `"}}`
	r := NewReader(strings.NewReader(large + "\r\n" + `{"v":"ä"}` + "\n" + "{\"v\":\"" + string([]byte{0xc3})))
	for range 2 {
		raw, err := r.Read()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Object(raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Read(); err == nil || errors.Is(err, io.EOF) {
		t.Fatalf("partial row result %v", err)
	}
	if _, err := NewReader(bytes.NewReader(make([]byte, MaxLine+1))).Read(); err == nil {
		t.Fatal("oversize accepted")
	}
	if _, err := NewReader(strings.NewReader("")).Read(); err != io.EOF {
		t.Fatalf("empty stream result %v", err)
	}
}

func FuzzObject(f *testing.F) {
	for _, seed := range []string{`{"a":[1,2],"b":"ä"}`, `{"a":3,"\u0061":4}`, `{"x":"\ud800"}`, "[{}]"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		first, err := Object(data)
		if err == nil && first == nil {
			t.Fatal("accepted a non-object")
		}
	})
}
