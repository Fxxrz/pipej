package source

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"pipej/internal/config"
	"pipej/internal/jsonl"
)

const (
	streamFormat   = "recording_snapshot-v1"
	maxStreamLine  = 2<<20 + 8192
	probeLimit     = 16 << 10
	probeTimeout   = 5 * time.Second
	streamExitWait = 2 * time.Second
	// Unprivileged stream capture can spend ten seconds joining its worker,
	// then up to 200ms writing its last frame.
	streamStopGrace = 12 * time.Second
)

var (
	ErrAsmondRejected = errors.New("Asmond refused the stream configuration (exit 2)")
	errCapabilities   = errors.New("invalid or incompatible Asmond stream capabilities")
	helpCommands      = regexp.MustCompile(`(?m)^positional arguments:\r?\n[ \t]+\{([a-z_,]+)\}[ \t]*\r?$`)
)

func (p *Plan) Check(ctx context.Context) error {
	if p.launch.Kind != "asmond" {
		return nil
	}
	p.transport, p.streamLineBytes = "asmond", 0
	if p.launch.Mode != config.AsmondRecordFollow {
		raw, code, err := p.probeOutput(ctx, "stream", "--capabilities")
		switch {
		case err != nil:
			return err
		case code == 0:
			maxLine, err := validateCapabilities(raw, p.launch, p.mock)
			if err != nil {
				return err
			}
			p.transport, p.streamLineBytes = config.AsmondDirect, maxLine
			return nil
		case p.launch.Mode == config.AsmondDirect || code != 2 || len(raw) != 0:
			return errCapabilities
		}

		// Argparse also uses exit 2 for a broken invocation. Require a CLI
		// command listing that actually identifies this as a legacy build.
		help, code, err := p.probeOutput(ctx, "--help")
		if err != nil {
			return err
		}
		if code != 0 || !legacyAsmondHelp(help) {
			return errCapabilities
		}
	}
	for _, action := range []string{"record", "follow"} {
		help, code, err := p.probeOutput(ctx, action, "--help")
		if err != nil {
			return err
		}
		if code != 0 || !strings.HasPrefix(string(help), "usage: ") {
			return errors.New("configured Asmond does not support record and follow")
		}
	}
	p.transport = config.AsmondRecordFollow
	return nil
}

func (p Plan) Transport() string { return p.transport }

func legacyAsmondHelp(raw []byte) bool {
	match := helpCommands.FindSubmatch(raw)
	if match == nil {
		return false
	}
	commands := strings.Split(string(match[1]), ",")
	return slices.Contains(commands, "record") && slices.Contains(commands, "follow") && !slices.Contains(commands, "stream")
}

func (p Plan) probeOutput(parent context.Context, args ...string) ([]byte, int, error) {
	if err := parent.Err(); err != nil {
		return nil, -1, err
	}
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	proc, err := p.startAsmond(args, true)
	if err != nil {
		return nil, -1, err
	}
	defer proc.stop()
	type output struct {
		raw []byte
		err error
	}
	read := make(chan output, 1)
	go func() {
		raw, err := io.ReadAll(io.LimitReader(proc.out, probeLimit+1))
		read <- output{raw, err}
	}()
	interrupted := func() error {
		if err := parent.Err(); err != nil {
			return err
		}
		return errors.New("Asmond compatibility check timed out")
	}
	select {
	case <-ctx.Done():
		return nil, -1, interrupted()
	case result := <-read:
		if result.err != nil || len(result.raw) > probeLimit {
			return nil, -1, errCapabilities
		}
		select {
		case <-ctx.Done():
			return nil, -1, interrupted()
		case <-proc.done:
			return result.raw, childExitCode(proc.err), nil
		}
	}
}

func validateCapabilities(raw []byte, launch config.Launch, mock bool) (int, error) {
	obj, err := jsonl.Object(raw)
	if err != nil {
		return 0, errCapabilities
	}
	if obj["type"] != "asmond_stream_capabilities" || obj["schema"] != json.Number("1") ||
		obj["recording_schema"] != json.Number("1") || obj["envelope_schema"] != json.Number("1") ||
		obj["file_output"] != false || obj["network"] != false || obj["sigkill_cleanup_guaranteed"] != false ||
		obj["power_authorization"] != "cached_noninteractive_sudo_only" {
		return 0, errCapabilities
	}
	if version, ok := obj["version"].(string); !ok || version == "" {
		return 0, errCapabilities
	}

	lineNumber, ok := obj["max_line_bytes"].(json.Number)
	if !ok {
		return 0, errCapabilities
	}
	line, err := lineNumber.Int64()
	if err != nil || line <= 0 || line > maxStreamLine {
		return 0, errCapabilities
	}

	minimum, minOK := capabilityNumber(obj["min_interval_s"])
	maximum, maxOK := capabilityNumber(obj["max_interval_s"])
	defaultInterval, defaultOK := capabilityNumber(obj["default_interval_s"])
	interval := float64(launch.IntervalSeconds)
	if !minOK || !maxOK || !defaultOK || minimum < 1 || maximum > 3600 ||
		defaultInterval < minimum || defaultInterval > maximum || interval < minimum || interval > maximum {
		return 0, errCapabilities
	}

	mockSupported, hasMock := obj["mock"].(bool)
	platforms := []string(nil)
	if !mock {
		if runtime.GOOS != "darwin" {
			return 0, errors.New("native Asmond streams require macOS")
		}
		platforms = []string{"Darwin"}
	}
	if !hasMock || mock && !mockSupported || !capabilitySupports(obj["native_platforms"], platforms...) ||
		!capabilitySupports(obj["formats"], streamFormat) ||
		!capabilitySupports(obj["groups"], launch.Groups...) ||
		!capabilitySupports(obj["default_groups"], "cpu", "memory") ||
		!capabilitySupports(obj["states"], "waiting", "fresh", "stale", "ended", "stopped", "error") {
		return 0, errCapabilities
	}
	return int(line), nil
}

func capabilityNumber(value any) (float64, bool) {
	n, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	return jsonl.Float(n)
}

func capabilitySupports(value any, required ...string) bool {
	values, ok := value.([]any)
	if !ok {
		return false
	}
	names := make(map[string]bool, len(values))
	for _, v := range values {
		name, ok := v.(string)
		if !ok || name == "" || names[name] {
			return false
		}
		names[name] = true
	}
	for _, name := range required {
		if !names[name] {
			return false
		}
	}
	return true
}

func (p Plan) runStream(ctx context.Context, consume Consume, running, unavailable func()) outcome {
	args := []string{"stream", "--format", streamFormat, "--groups", strings.Join(p.launch.Groups, ","),
		"--interval", strconv.Itoa(p.launch.IntervalSeconds)}
	if p.launch.DurationSeconds > 0 {
		args = append(args, "--duration", strconv.Itoa(p.launch.DurationSeconds))
	}
	if p.mock {
		args = append(args, "--mock")
	}
	proc, err := p.startAsmond(args, true)
	if err != nil {
		return outcome{err: err}
	}
	interval := time.Duration(p.launch.IntervalSeconds) * time.Second
	idle := time.Duration(p.launch.IdleSeconds) * time.Second
	if idle == 0 {
		idle = max(startupLimit, 3*interval)
	}
	policy := outputPolicy{startup: max(startupLimit, 2*interval), idle: idle, streamLineBytes: p.streamLineBytes, finiteStream: p.launch.DurationSeconds > 0}
	return readOutput(ctx, proc, nil, policy, consume, running, unavailable)
}

func childExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func streamExit(ctx context.Context, proc *child, state FrameState) (err error, retryable bool) {
	if !await(ctx, proc.done, streamExitWait) {
		return errors.New("Asmond stream did not exit after its output ended"), true
	}
	switch code := childExitCode(proc.err); {
	case code == 2:
		return ErrAsmondRejected, false
	case code == 0 && state == Completed:
		return nil, false
	case state == Observation:
		return errors.New("Asmond stream ended without a complete terminal frame"), true
	default:
		return errors.New("Asmond stream stopped unexpectedly or failed"), true
	}
}
