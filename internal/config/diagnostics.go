package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"unicode/utf8"

	"pipej/internal/jsonl"
)

func jsonProblem(raw []byte, strictErr error) error {
	var duplicate *jsonl.DuplicateKeyError
	if errors.As(strictErr, &duplicate) {
		return atPosition(raw, duplicate.Offset, duplicate.Error())
	}
	// Use only the scanner's position. Its error message may include input.
	var syntax *json.SyntaxError
	var document json.RawMessage
	if errors.As(json.Unmarshal(raw, &document), &syntax) {
		return atPosition(raw, syntax.Offset, "invalid JSON syntax")
	}
	return strictErr
}

func atPosition(raw []byte, offset int64, message string) error {
	before := raw[:max(0, min(len(raw), int(offset)-1))]
	line := 1 + bytes.Count(before, []byte{'\n'})
	column := 1 + utf8.RuneCount(before[bytes.LastIndexByte(before, '\n')+1:])
	return fmt.Errorf("line %d, column %d: %s", line, column, message)
}

var (
	errNotRegular    = errors.New("a regular file is required")
	errUntrustedCA   = errors.New("CA file and directory path must be protected against modification by other accounts")
	errNotPrivate    = errors.New("file must belong to the current user and have owner-only permissions (e.g. chmod 600)")
	errTooLarge      = errors.New("file exceeds the size limit")
	errSecretContent = errors.New("file must contain one non-empty line without NUL bytes")
)

func fileProblem(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "file not found"
	case errors.Is(err, fs.ErrPermission):
		return "permission denied"
	case errors.Is(err, syscall.ELOOP):
		return "symbolic links are not allowed"
	case err == errNotRegular, err == errUntrustedCA, err == errNotPrivate, err == errTooLarge, err == errSecretContent:
		return err.Error()
	default:
		return "cannot read file"
	}
}
