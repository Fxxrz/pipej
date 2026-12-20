// Package config validates configuration before the bridge reads stdin or dials.
package config

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"pipej/internal/jsonl"
	"pipej/internal/pathtrust"
	"pipej/internal/profile"
	"pipej/internal/telemetry"
)

// SnapshotTopicRoot is reserved for telemetry state and cannot be an HA prefix.
const SnapshotTopicRoot = "pipej"

// MaxDocumentBytes applies to both loaded and saved configuration documents.
const MaxDocumentBytes = 64 << 10

type Broker struct {
	Address  string
	TLS      *tls.Config
	Username string
	Password []byte
}

type HomeAssistant struct {
	Prefix string `json:"prefix"`
	Name   string `json:"device_name"`
}

type Config struct {
	Profile string
	Source  profile.Source
	Mock    bool
	Device  string
	Broker  Broker
	HA      *HomeAssistant
	Launch  *Launch
}

// Document is the editable configuration. Validate before starting a bridge.
type Document struct {
	Schema   int                    `json:"schema"`
	Profile  string                 `json:"profile"`
	Mock     *bool                  `json:"mock"`
	DeviceID string                 `json:"device_id"`
	Allow    []string               `json:"metric_allowlist"`
	Generic  *profile.GenericConfig `json:"generic"`
	Broker   BrokerSettings         `json:"mqtt"`
	HA       *HomeAssistant         `json:"home_assistant,omitempty"`
	Launch   *Launch                `json:"launch,omitempty"`
}

type BrokerSettings struct {
	Address        string `json:"address"`
	LocalPlaintext bool   `json:"local_plaintext"`
	CAFile         string `json:"ca_file"`
	UsernameFile   string `json:"username_file"`
	PasswordFile   string `json:"password_file"`
}

func Load(path string) (Config, error) {
	doc, err := Read(path)
	if err != nil {
		return Config{}, err
	}
	return doc.Validate()
}

func Read(path string) (Document, error) {
	raw, err := readRegular(path, MaxDocumentBytes, callerSelected)
	if err != nil {
		return Document{}, fmt.Errorf("config file: %s", fileProblem(err))
	}
	obj, err := jsonl.Object(raw)
	if err != nil {
		return Document{}, jsonProblem(raw, err)
	}
	if !lowerKeys(obj) {
		return Document{}, errors.New("configuration field names must use lowercase ASCII letters and underscores")
	}
	// encoding/json would silently turn a null array member into an empty
	// string. Keep explicit empty command arguments distinct from invalid input.
	if launch, ok := obj["launch"].(map[string]any); ok {
		if args, ok := launch["args"].([]any); ok {
			for i, arg := range args {
				if arg == nil {
					return Document{}, fmt.Errorf("launch.args[%d]: expected a string", i)
				}
			}
		}
	}
	var f Document
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&f); err != nil {
		var field *json.UnmarshalTypeError
		if errors.As(err, &field) {
			// Field comes from the declared JSON tags. The rejected value is private.
			return Document{}, atPosition(raw, field.Offset, field.Field+": invalid type or value out of range")
		}
		return Document{}, errors.New("unknown configuration field; check field names for the selected profile")
	}
	return f, nil
}

func lowerKeys(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if key != strings.ToLower(key) || !lowerKeys(child) {
				return false
			}
			for _, c := range key {
				if !(c >= 'a' && c <= 'z' || c == '_') {
					return false
				}
			}
		}
	case []any:
		for _, child := range value {
			if !lowerKeys(child) {
				return false
			}
		}
	}
	return true
}

func (f Document) Validate() (Config, error) {
	if f.Schema != 1 {
		return Config{}, errors.New("schema: must be 1")
	}
	if f.Mock == nil {
		return Config{}, errors.New("mock: must be explicitly true or false")
	}
	if _, err := hex.DecodeString(f.DeviceID); err != nil || len(f.DeviceID) != 24 || f.DeviceID != strings.ToLower(f.DeviceID) {
		return Config{}, errors.New("device_id must be 24 lowercase hexadecimal characters")
	}
	c := Config{Profile: f.Profile, Mock: *f.Mock, HA: f.HA, Device: f.DeviceID, Launch: f.Launch}
	var err error
	switch {
	case f.Profile == "asmond" && f.Generic != nil:
		return Config{}, errors.New("generic: remove this section when profile is asmond")
	case f.Profile == "generic" && f.Generic == nil:
		return Config{}, errors.New("generic: section required when profile is generic")
	case f.Profile == "asmond":
		c.Source, err = profile.NewAsmond(f.Allow, c.Mock)
	case f.Profile == "generic":
		c.Source, err = profile.NewGeneric(*f.Generic, f.Allow, c.Mock)
	default:
		return Config{}, errors.New("profile: choose asmond or generic")
	}
	if err != nil {
		return Config{}, err
	}
	if c.HA != nil {
		if !topicPrefix(c.HA.Prefix) {
			return Config{}, errors.New("home_assistant.prefix: invalid or reserved MQTT topic prefix")
		}
		if !telemetry.ValidName(c.HA.Name) {
			return Config{}, errors.New("home_assistant.device_name: invalid or missing device name")
		}
	}
	if f.Launch != nil {
		if err := f.Launch.Validate(f.Profile); err != nil {
			return Config{}, err
		}
		if f.Launch.Kind == "asmond" {
			allowed := profile.AsmondMetricIDs(f.Launch.AsmondGroups()...)
			for i, metric := range f.Allow {
				if !slices.Contains(allowed, metric) {
					return Config{}, fmt.Errorf("metric_allowlist[%d]: metric requires an Asmond group that is not enabled for managed collection", i)
				}
			}
		}
	}
	c.Broker, err = f.Broker.validate(c.Mock)
	return c, err
}

func topicPrefix(prefix string) bool {
	parts := strings.Split(prefix, "/")
	if len(parts) > 4 || parts[0] == SnapshotTopicRoot {
		return false
	}
	for _, part := range parts {
		if !telemetry.ValidID(part) {
			return false
		}
	}
	return true
}

func (f BrokerSettings) validate(mock bool) (Broker, error) {
	host, portText, err := net.SplitHostPort(f.Address)
	port, portErr := strconv.ParseUint(portText, 10, 16)
	if err != nil || portErr != nil || port == 0 || !validHost(host) {
		return Broker{}, errors.New("mqtt.address: expected host and numeric port (e.g. broker.example:8883)")
	}
	b := Broker{Address: f.Address}
	if f.LocalPlaintext {
		ip, err := netip.ParseAddr(host)
		if !mock || err != nil || !ip.IsLoopback() || f.CAFile != "" || f.UsernameFile != "" || f.PasswordFile != "" {
			return Broker{}, errors.New("mqtt.local_plaintext: requires mock mode, a literal loopback address and no credential or CA files")
		}
		return b, nil
	}
	username, err := secret(f.UsernameFile)
	if err != nil {
		return Broker{}, fmt.Errorf("mqtt.username_file: %s", fileProblem(err))
	}
	if !utf8.Valid(username) {
		return Broker{}, errors.New("mqtt.username_file: expected valid UTF-8")
	}
	password, err := secret(f.PasswordFile)
	if err != nil {
		return Broker{}, fmt.Errorf("mqtt.password_file: %s", fileProblem(err))
	}
	b.Username, b.Password = string(username), password
	b.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if f.CAFile != "" {
		pem, err := readRegular(f.CAFile, 256<<10, protectedCA)
		if err != nil {
			return Broker{}, fmt.Errorf("mqtt.ca_file: %s", fileProblem(err))
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return Broker{}, errors.New("mqtt.ca_file: expected PEM CA certificates")
		}
		b.TLS.RootCAs = roots
	}
	return b, nil
}

func validHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func secret(path string) ([]byte, error) {
	raw, err := readRegular(path, 4096, privateSecret)
	if err != nil {
		return nil, err
	}
	if bytes.HasSuffix(raw, []byte("\n")) {
		raw = bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
	}
	if len(raw) == 0 || bytes.IndexAny(raw, "\x00\r\n") >= 0 {
		return nil, errSecretContent
	}
	return raw, nil
}

type fileAccess int

const (
	callerSelected fileAccess = iota
	protectedCA
	privateSecret
)

func readRegular(path string, limit int64, access fileAccess) ([]byte, error) {
	var checked os.FileInfo
	unsafePath := errUntrustedCA
	if access == privateSecret {
		unsafePath = errNotPrivate
	}
	if access != callerSelected && path != "" {
		if !filepath.IsAbs(path) {
			dir, err := os.Getwd()
			if err != nil {
				return nil, unsafePath
			}
			path = dir + "/" + path
		}
		canonical, info, err := pathtrust.Resolve(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err != nil {
			return nil, unsafePath
		}
		leaf, err := os.Lstat(path)
		if err != nil || !os.SameFile(info, leaf) {
			return nil, unsafePath
		}
		path, checked = canonical, info
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "")
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	if checked != nil && !os.SameFile(checked, info) {
		return nil, unsafePath
	}
	if access == protectedCA && !pathtrust.TrustedFile(path, info) {
		return nil, errUntrustedCA
	}
	if access == privateSecret && !pathtrust.Private(path, info) {
		return nil, errNotPrivate
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > int(limit) {
		return nil, errTooLarge
	}
	return data, err
}
