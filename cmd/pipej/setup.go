package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"pipej/internal/config"
	"pipej/internal/localstate"
	"pipej/internal/mqtt"
	"pipej/internal/profile"
	"pipej/internal/source"
	"pipej/internal/telemetry"
)

var (
	errInputClosed    = errors.New("terminal input closed")
	errSetupBack      = errors.New("previous setup step")
	errSetupCancelled = errors.New("setup cancelled")
)

type prompts struct {
	ctx     context.Context
	out     io.Writer
	request chan struct{}
	lines   <-chan string
	wizard  bool
	err     error
}

func interactive(input io.Reader, output io.Writer) bool {
	in, inOK := input.(*os.File)
	out, outOK := output.(*os.File)
	if !inOK || in == nil || !outOK || !supportsStatusView(out) {
		return false
	}
	_, _, ok := terminalSize(in)
	return ok
}

func newPrompts(ctx context.Context, input io.Reader, out io.Writer) *prompts {
	request := make(chan struct{})
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 4096), 8192)
		for {
			select {
			case <-request:
			case <-ctx.Done():
				return
			}
			if !scanner.Scan() {
				return
			}
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return &prompts{ctx: ctx, out: out, request: request, lines: lines}
}

func safeLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, text)
}

func (p *prompts) text(label, initial string) string {
	return p.field(label, initial, safeLine(initial), false)
}

func (p *prompts) field(label, initial, hint string, literal bool) string {
	if p.err != nil {
		return initial
	}
	fmt.Fprint(p.out, label)
	if hint != "" {
		fmt.Fprintf(p.out, " [%s]", hint)
	}
	fmt.Fprint(p.out, ": ")
	select {
	case <-p.ctx.Done():
		p.err = errInputClosed
		return initial
	case p.request <- struct{}{}:
	}
	select {
	case <-p.ctx.Done():
		p.err = errInputClosed
	case line, ok := <-p.lines:
		if !ok {
			p.err = errInputClosed
			return initial
		}
		answer := line
		if !literal {
			answer = strings.TrimSpace(line)
		} else if answer == ":empty" {
			return ""
		} else if strings.HasPrefix(answer, "::") {
			return answer[1:]
		}
		if p.wizard {
			switch answer {
			case ":back":
				p.err = errSetupBack
				return initial
			case ":cancel":
				p.err = errSetupCancelled
				return initial
			}
		}
		if answer != "" {
			return answer
		}
	}
	return initial
}

func (p *prompts) yes(label string, initial bool) bool {
	answer := "n"
	if initial {
		answer = "y"
	}
	value := strings.ToLower(p.text(label+" (y/n)", answer))
	if p.err != nil {
		return false
	}
	switch value {
	case "y", "yes", "j", "ja":
		return true
	case "n", "no", "nein":
		return false
	default:
		p.fail(errors.New("answer y or n"))
		return initial
	}
}

func (p *prompts) fail(err error) {
	if p.err == nil {
		p.err = err
	}
}

func (p *prompts) number(label string, initial, low, high int) int {
	value, err := strconv.Atoi(p.text(label, strconv.Itoa(initial)))
	if err != nil || value < low || value > high {
		p.fail(fmt.Errorf("enter a number in %d–%d", low, high))
		return initial
	}
	return value
}

func csv(text string) []string {
	if text == "" {
		return nil
	}
	parts := strings.Split(text, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func optionalText(text string) *string {
	if text == "" || text == "-" {
		return nil
	}
	return &text
}

func (p *prompts) localPath(label, initial string, optional bool) string {
	text := p.text(label, initial)
	if optional && (text == "-" || text == "") {
		return ""
	}
	if strings.HasPrefix(text, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			text = filepath.Join(home, text[2:])
		}
	}
	if !filepath.IsAbs(text) || safeLine(text) != text {
		p.fail(errors.New("enter an absolute local path"))
	}
	return text
}

func setupProfile(p *prompts, profiles localstate.Profiles, name string, previous *config.Document) error {
	var doc config.Document
	if previous != nil {
		doc = *previous
	} else {
		var id [12]byte
		if _, err := rand.Read(id[:]); err != nil {
			return errors.New("could not generate a stable device ID")
		}
		if _, err := profiles.Path(name); err != nil {
			return err
		}
		doc.Schema, doc.DeviceID = 1, hex.EncodeToString(id[:])
	}
	p.wizard = true
	defer func() { p.wizard = false }()
	fmt.Fprintln(p.out, "\n:back zum vorherigen Schritt · :cancel zum Abbrechen")
	titles := [...]string{"Quelle und Metriken", "MQTT und Home Assistant", "Prüfen und speichern"}
	for step := 0; step < len(titles); {
		fmt.Fprintf(p.out, "\n%d/%d %s\n", step+1, len(titles), titles[step])
		draft := doc
		switch step {
		case 0:
			setupSource(p, &draft, previous != nil)
		case 1:
			setupBroker(p, name, &draft)
		case 2:
			returnTo, err := reviewProfile(p, profiles, name, doc, previous)
			switch {
			case errors.Is(err, errSetupBack):
				p.err = nil
				step--
				continue
			case err != nil:
				return err
			case returnTo >= 0:
				step = returnTo
				continue
			default:
				return nil
			}
		}
		switch {
		case errors.Is(p.err, errSetupBack):
			p.err = nil
			if step > 0 {
				step--
			} else {
				fmt.Fprintln(p.out, "Das ist der erste Schritt.")
			}
		case errors.Is(p.err, errInputClosed), errors.Is(p.err, errSetupCancelled):
			return p.err
		case p.err != nil:
			fmt.Fprintln(p.out, safeLine(p.err.Error()))
			p.err = nil
		default:
			doc = draft
			step++
		}
	}
	return nil
}

func setupSource(p *prompts, doc *config.Document, existing bool) {
	previousKind := doc.Profile
	if !existing {
		initial := doc.Profile
		if initial == "" {
			initial = "asmond"
		}
		kind := p.text("Telemetry profile (asmond/generic)", initial)
		if doc.Profile != kind {
			doc.Launch, doc.Generic, doc.Allow = nil, nil, nil
		}
		doc.Profile = kind
	}
	if !existing || doc.Mock == nil {
		mock := p.yes("Generated mock data", doc.Mock != nil && *doc.Mock)
		doc.Mock = &mock
	}
	if p.err != nil {
		return
	}
	if doc.Profile != "asmond" && doc.Profile != "generic" {
		p.fail(errors.New("choose asmond or generic"))
		return
	}
	doc.Launch = setupLaunch(p, doc.Profile, doc.Launch, previousKind == doc.Profile)
	if p.err != nil {
		return
	}
	if doc.Profile == "asmond" {
		available := profile.AsmondMetricIDs()
		if doc.Launch != nil && doc.Launch.Kind == "asmond" {
			available = profile.AsmondMetricIDs(doc.Launch.AsmondGroups()...)
		}
		fmt.Fprintln(p.out, "Available Asmond metrics", strings.Join(available, ", "))
		suggested := doc.Allow
		if len(suggested) == 0 {
			for _, key := range []string{"cpu_usage", "ram_used", "ram_used_pct", "ram_pressure"} {
				if slices.Contains(available, key) {
					suggested = append(suggested, key)
				}
			}
			if len(suggested) == 0 {
				suggested = available
			}
		}
		doc.Allow = csv(p.text("Metric IDs (comma-separated)", strings.Join(suggested, ",")))
	} else if doc.Generic == nil || p.yes("Edit generic mappings", false) {
		doc.Generic, doc.Allow = setupGeneric(p, doc.Generic, doc.Allow)
	}
}

func setupBroker(p *prompts, name string, doc *config.Document) {
	if doc.Broker.Address == "" {
		doc.Broker.Address = "localhost:8883"
	}
	doc.Broker.Address = p.text("MQTT host:port", doc.Broker.Address)
	doc.Broker.LocalPlaintext = *doc.Mock && p.yes("Use isolated loopback plaintext for this mock test", doc.Broker.LocalPlaintext)
	if doc.Broker.LocalPlaintext {
		doc.Broker.UsernameFile, doc.Broker.PasswordFile, doc.Broker.CAFile = "", "", ""
	} else {
		doc.Broker.UsernameFile = p.localPath("Username file (0600)", doc.Broker.UsernameFile, false)
		doc.Broker.PasswordFile = p.localPath("Password file (0600)", doc.Broker.PasswordFile, false)
		doc.Broker.CAFile = p.localPath("CA file (- for system roots)", doc.Broker.CAFile, true)
	}
	if p.yes("Enable Home Assistant discovery", doc.HA != nil) {
		ha := config.HomeAssistant{Prefix: "homeassistant", Name: name}
		if doc.HA != nil {
			ha = *doc.HA
		}
		ha.Prefix = p.text("Discovery prefix", ha.Prefix)
		ha.Name = p.text("Home Assistant device name", ha.Name)
		doc.HA = &ha
	} else {
		doc.HA = nil
	}
}

func reviewProfile(p *prompts, profiles localstate.Profiles, name string, doc config.Document, previous *config.Document) (int, error) {
	cfg, err := doc.Validate()
	if err != nil {
		fmt.Fprintln(p.out, "Konfiguration ungültig.", safeLine(err.Error()))
		return reviseSetup(p)
	}
	fmt.Fprintln(p.out, "Profil", name)
	fmt.Fprintln(p.out, "Geräte-ID", safeLine(doc.DeviceID))
	fmt.Fprintln(p.out, "Broker", safeLine(doc.Broker.Address))
	fmt.Fprintln(p.out, "Metriken", safeLine(strings.Join(doc.Allow, ", ")))
	if cfg.Launch != nil {
		plan, err := source.Prepare(cfg, "")
		if err != nil {
			fmt.Fprintln(p.out, "Quelle kann nicht vorbereitet werden.", safeLine(err.Error()))
			return reviseSetup(p)
		}
		printLaunchReview(p.out, plan.LaunchConfig())
		if cfg.Launch.Kind == "asmond" && p.yes("Run the shown Asmond program to check stream or recorder compatibility", false) {
			if err := plan.Check(p.ctx); err != nil {
				fmt.Fprintln(p.out, "Asmond-Prüfung fehlgeschlagen.", safeLine(err.Error()))
				return reviseSetup(p)
			}
			fmt.Fprintln(p.out, "Asmond input mode", plan.Transport())
		}
		if p.err != nil {
			return -1, p.err
		}
	} else {
		fmt.Fprintln(p.out, "Quelle stdin")
	}
	if doc.HA != nil {
		fmt.Fprintln(p.out, "Home Assistant", safeLine(doc.HA.Name), "·", safeLine(doc.HA.Prefix))
	} else {
		fmt.Fprintln(p.out, "Home Assistant Discovery aus")
	}
	printConfigCheck(p.out, cfg)
	if p.yes("Test MQTT connection now", false) {
		fmt.Fprintln(p.out, "Teste MQTT-Anmeldung …")
		if err := mqtt.Probe(p.ctx, cfg.Broker); err != nil {
			fmt.Fprintln(p.out, "MQTT probe failed.", safeLine(err.Error()))
		} else {
			fmt.Fprintln(p.out, "MQTT login confirmed. Topic ACLs require a separate check.")
		}
	}
	save := p.yes("Save this profile", false)
	if p.err != nil {
		return -1, p.err
	}
	if !save {
		return -1, errSetupCancelled
	}
	if err := profiles.Save(name, doc, previous); err != nil {
		return -1, err
	}
	fmt.Fprintln(p.out, "Saved profile", name)
	return -1, nil
}

func printLaunchReview(out io.Writer, launch config.Launch) {
	fmt.Fprintln(out, "Programm", safeLine(launch.Executable))
	if launch.Kind == "command" {
		fmt.Fprintf(out, "Programmargumente: %d · Werte ausgeblendet\n", len(launch.Args))
		fmt.Fprintln(out, "Verwende für Zugangsdaten keine Programmargumente.")
		return
	}
	if launch.Script != "" {
		fmt.Fprintln(out, "Asmond-Skript", safeLine(launch.Script))
	}
	fmt.Fprintf(out, "Asmond: %s · %s · alle %d s · Limit %d s (0 = fortlaufend)\n",
		launch.Mode, strings.Join(launch.Groups, ", "), launch.IntervalSeconds, launch.DurationSeconds)
}

func reviseSetup(p *prompts) (int, error) {
	answer := p.text("Schritt korrigieren (1 Quelle / 2 MQTT)", "2")
	if answer == "1" {
		return 0, p.err
	}
	return 1, p.err
}

func setupLaunch(p *prompts, kind string, previous *config.Launch, keepStdin bool) *config.Launch {
	l := config.Launch{Kind: "command"}
	if kind == "asmond" {
		l.Kind, l.IntervalSeconds, l.DurationSeconds = "asmond", 10, 3600
	}
	if previous != nil {
		l = *previous
	}
	initial := l.Kind
	if previous == nil && keepStdin {
		initial = "stdin"
	}
	chosen := p.text("Input (stdin/command/asmond)", initial)
	if chosen == "stdin" {
		return nil
	}
	if chosen != "command" && chosen != "asmond" {
		p.fail(errors.New("choose stdin, command, or asmond"))
		return nil
	}
	if l.Kind != chosen {
		l = config.Launch{Kind: chosen}
		if chosen == "asmond" {
			l.IntervalSeconds, l.DurationSeconds = 10, 3600
		}
	}
	if l.Executable == "" && chosen == "asmond" {
		if path, err := exec.LookPath("asmond"); err == nil && filepath.IsAbs(path) {
			l.Executable = path
		}
	}
	l.Executable = p.localPath("Local executable", l.Executable, false)
	if chosen == "command" {
		l.IdleSeconds = p.number("Silence timeout in seconds (0 disables restart on silence)", l.IdleSeconds, 0, 86400)
		l.IntervalSeconds, l.DurationSeconds = 0, 0
		count := p.number("Number of literal arguments", len(l.Args), 0, 32)
		args := make([]string, count)
		for i := range args {
			label := fmt.Sprintf("Argument %d", i+1)
			var existing string
			if i < len(l.Args) {
				existing = l.Args[i]
			}
			args[i] = p.field(label, existing, "Enter behält Vorgabe, :empty leert, :: für führenden Doppelpunkt", true)
		}
		l.Args = args
		return &l
	}
	mode := l.Mode
	if mode == "" {
		mode = config.AsmondAuto
	}
	l.Mode = p.text("Asmond transport (auto/direct/record_follow)", mode)
	l.IdleSeconds = p.number("Silence timeout in seconds (0 uses the transport default)", l.IdleSeconds, 0, 86400)
	l.Script = p.localPath("Optional asmond.py path for a Python executable (- for installed CLI)", l.Script, true)
	groups := strings.Join(l.Groups, ",")
	if groups == "" {
		groups = "cpu,memory"
	}
	l.Groups = csv(p.text("Capture groups (cpu,memory,temperatures,battery)", groups))
	interval := l.IntervalSeconds
	if interval == 0 {
		interval = 10
	}
	l.IntervalSeconds = p.number("Sampling interval in seconds", interval, 1, 3600)
	l.DurationSeconds = p.number("Run limit in seconds (0 continuous in direct mode, 1 hour otherwise)", l.DurationSeconds, 0, 86400)
	return &l
}

func setupGeneric(p *prompts, previous *profile.GenericConfig, allowed []string) (*profile.GenericConfig, []string) {
	if previous == nil {
		previous = &profile.GenericConfig{TimeBasis: telemetry.Receive, StaleAfterMS: 5000}
	}
	pointerDefault := func(value *string, fallback string) string {
		if value == nil {
			return fallback
		}
		return *value
	}
	basis := telemetry.Basis(p.text("Time basis (receive_time/source_timestamp)", string(previous.TimeBasis)))
	g := &profile.GenericConfig{
		TimeBasis: basis, StaleAfterMS: p.number("Freshness limit in milliseconds", previous.StaleAfterMS, 1, 604800000),
	}
	if basis == telemetry.SourceTime {
		g.TimestampPath = optionalText(p.text("Timestamp JSON Pointer", pointerDefault(previous.TimestampPath, "/timestamp")))
	}
	g.AvailablePath = optionalText(p.text("Source availability JSON Pointer (- for none)", pointerDefault(previous.AvailablePath, "-")))
	g.MockPath = optionalText(p.text("Mock flag JSON Pointer (- for none)", pointerDefault(previous.MockPath, "-")))
	count := p.number("Number of metrics", max(1, len(previous.Metrics)), 1, telemetry.MaxMetrics)
	var ids []string
	for i := 0; i < count && p.err == nil; i++ {
		var old profile.Mapping
		if i < len(previous.Metrics) {
			old = previous.Metrics[i]
		}
		m := setupMapping(p, i+1, old)
		g.Metrics = append(g.Metrics, m)
		// Preserve the allowlist on edited profiles. New mappings are enabled.
		if old.ID == "" || slices.Contains(allowed, old.ID) {
			ids = append(ids, m.ID)
		}
	}
	return g, ids
}

func setupMapping(p *prompts, index int, old profile.Mapping) profile.Mapping {
	id := p.text(fmt.Sprintf("Metric %d ID", index), old.ID)
	if old.ID == "" {
		old.Name, old.Path, old.Type = id, "/"+id, telemetry.Number
	}
	available := "-"
	if old.AvailablePath != nil {
		available = *old.AvailablePath
	}
	unit := old.Unit
	if unit == "" {
		unit = "-"
	}
	m := profile.Mapping{
		ID: id, Name: p.text("Metric name", old.Name), Path: p.text("Value JSON Pointer", old.Path),
		Type:          telemetry.Kind(p.text("Metric type (number/integer/boolean)", string(old.Type))),
		Unit:          p.text("Unit (- for none)", unit),
		AvailablePath: optionalText(p.text("Metric availability JSON Pointer (- for none)", available)),
	}
	if m.Unit == "-" {
		m.Unit = ""
	}
	return m
}
