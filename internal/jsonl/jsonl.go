// Package jsonl reads bounded, strict UTF-8 JSON objects.
package jsonl

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// A 2 MiB Asmond row can expand by a factor of three when escaped,
	// with extra space needed for the follow envelope.
	MaxLine  = 8 << 20
	maxDepth = 24
	maxNodes = 32768
)

var ErrIncompleteLine = errors.New("incomplete JSONL line at EOF")

type Reader struct {
	input *bufio.Reader
	limit int
}

func NewReader(input io.Reader) *Reader {
	return NewLimitedReader(input, MaxLine)
}

// NewLimitedReader also accepts a smaller protocol line limit, including the newline.
func NewLimitedReader(input io.Reader, limit int) *Reader {
	return &Reader{input: bufio.NewReaderSize(input, 32<<10), limit: min(limit, MaxLine)}
}

func (r *Reader) Read() ([]byte, error) {
	var line []byte
	for {
		part, err := r.input.ReadSlice('\n')
		if len(line)+len(part) > r.limit {
			if r.limit == MaxLine {
				return nil, errors.New("JSONL line exceeds 8 MiB")
			}
			return nil, errors.New("JSONL line exceeds the source size limit")
		}
		switch err {
		case nil:
			return append(line, part[:len(part)-1]...), nil
		case bufio.ErrBufferFull:
			line = append(line, part...)
		case io.EOF:
			if len(line)+len(part) == 0 {
				return nil, io.EOF
			}
			return nil, ErrIncompleteLine
		default:
			return nil, errors.New("stdin read failed")
		}
	}
}

// DuplicateKeyError identifies the end of the repeated key without storing its text.
type DuplicateKeyError struct {
	Offset int64
}

func (*DuplicateKeyError) Error() string { return "duplicate JSON key" }

// Object checks all keys and numbers, including those outside the selected profile.
func Object(raw []byte) (map[string]any, error) {
	if len(raw) > MaxLine || !utf8.Valid(raw) || !validUnicodeEscapes(raw) {
		return nil, errors.New("invalid UTF-8, Unicode escape, or JSON size")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	nodes := 0
	value, err := parse(d, 0, &nodes)
	if err != nil {
		return nil, err
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("JSON object required")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("extra input after JSON object")
	}
	return obj, nil
}

func parse(d *json.Decoder, depth int, nodes *int) (any, error) {
	*nodes = *nodes + 1
	if depth > maxDepth || *nodes > maxNodes {
		return nil, errors.New("JSON structure exceeds depth or node limit")
	}
	token, err := d.Token()
	if err != nil {
		return nil, errors.New("malformed JSON")
	}
	switch token {
	case json.Delim('{'):
		obj := make(map[string]any)
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, errors.New("malformed JSON key")
			}
			if _, duplicate := obj[name]; duplicate {
				return nil, &DuplicateKeyError{Offset: d.InputOffset()}
			}
			item, err := parse(d, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			obj[name] = item
		}
		return obj, closeContainer(d, '}')
	case json.Delim('['):
		var array []any
		for d.More() {
			item, err := parse(d, depth+1, nodes)
			if err != nil {
				return nil, err
			}
			array = append(array, item)
		}
		return array, closeContainer(d, ']')
	}
	if number, ok := token.(json.Number); ok {
		if _, ok := Float(number); !ok {
			return nil, errors.New("JSON number outside supported range")
		}
	}
	return token, nil
}

// Float rejects overflow and nonzero JSON numbers rounded all the way to zero.
func Float(n json.Number) (float64, bool) {
	f, err := n.Float64()
	if err != nil {
		return 0, false
	}
	if f == 0 {
		coefficient := string(n)
		if end := strings.IndexAny(coefficient, "eE"); end >= 0 {
			coefficient = coefficient[:end]
		}
		if strings.ContainsAny(coefficient, "123456789") {
			return 0, false
		}
	}
	return f, true
}

func closeContainer(d *json.Decoder, end json.Delim) error {
	if token, err := d.Token(); err != nil || token != end {
		return errors.New("malformed JSON container")
	}
	return nil
}

// encoding/json silently replaces unpaired surrogate escapes. Reject them before
// decoding so malformed keys cannot alias a configured path containing U+FFFD.
func validUnicodeEscapes(raw []byte) bool {
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 {
			return true
		}
		raw = raw[i+1:]
		if len(raw) == 0 {
			return false
		}
		if raw[0] != 'u' {
			raw = raw[1:]
			continue
		}
		first, ok := codeUnit(raw)
		if !ok || (first >= 0xDC00 && first <= 0xDFFF) {
			return false
		}
		raw = raw[5:]
		if first < 0xD800 || first > 0xDBFF {
			continue
		}
		if len(raw) < 6 || raw[0] != '\\' || raw[1] != 'u' {
			return false
		}
		second, ok := codeUnit(raw[1:])
		if !ok || second < 0xDC00 || second > 0xDFFF {
			return false
		}
		raw = raw[6:]
	}
}

func codeUnit(escape []byte) (uint64, bool) {
	if len(escape) < 5 {
		return 0, false
	}
	value, err := strconv.ParseUint(string(escape[1:5]), 16, 16)
	return value, err == nil
}
