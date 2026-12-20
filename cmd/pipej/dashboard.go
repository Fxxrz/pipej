package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"pipej/internal/config"
	"pipej/internal/localstate"
	"pipej/internal/mqtt"
	"pipej/internal/telemetry"
)

var menuActions = [...]struct{ title, help string }{
	{"Profil auswählen", "Ein gespeichertes Profil für Prüfung oder Start wählen."},
	{"Profil einrichten", "Ein Profil anlegen oder bearbeiten. Änderungen brauchen eine Speicherbestätigung."},
	{"Konfiguration prüfen", "Profil offline prüfen und auf Wunsch die MQTT-Anmeldung testen."},
	{"Quelle starten", "Das ausgewählte Profil starten und seine Daten an den Broker senden."},
	{"Quelle stoppen", "Den in diesem Menü gestarteten Lauf sauber beenden."},
	{"Quelle neu starten", "Den aktiven Lauf beenden und mit demselben Profil erneut starten."},
	{"Diagnose öffnen", "Zähler, letzte Fehler und die letzten Ereignisse des Menüs anzeigen."},
}

type menuAction int

const (
	selectProfile menuAction = iota
	setupMenuProfile
	checkMenuProfile
	startMenuSource
	stopMenuSource
	restartMenuSource
	showDiagnostics
	noMenuAction
)

type dashboard struct {
	ctx       context.Context
	profiles  localstate.Profiles
	term      menuTerminal
	names     []string
	selected  string
	active    *menuRun
	status    runStatus
	stopping  bool
	restart   bool
	focus     int
	page      string
	cursor    int
	notice    string
	lastError string
	events    []string
}

func runMenu(input io.Reader, stderr io.Writer) int {
	output := terminalOutput{stderr.(*os.File)}
	profiles, err := localstate.UserProfiles()
	if err != nil {
		return configExit(err, output)
	}
	ctx, cancel := signalContext(true)
	defer cancel()
	d := dashboard{
		ctx: ctx, profiles: profiles,
		term: menuTerminal{input: input.(*os.File), output: output.screen},
	}
	defer func() {
		_ = d.term.leave()
		if d.active != nil {
			d.active.stop()
		}
	}()
	names, err := profiles.Names()
	if err != nil {
		return configExit(err, output)
	}
	for _, name := range names {
		doc, err := profiles.Read(name)
		if err != nil {
			continue
		}
		if _, err := doc.Validate(); err == nil {
			d.selected = name
			break
		}
	}
	if d.selected == "" {
		d.focus = int(setupMenuProfile)
		d.notice = "Kein gültiges Profil. Mit Enter einrichten."
	}
	if err := d.term.enter(); err != nil {
		return configExit(err, output)
	}

	color := os.Getenv("NO_COLOR") == ""
	var keys menuKeys
	var previous string
	refresh := true
	nextRefresh := time.Now()
	for ctx.Err() == nil {
		now := time.Now()
		if refresh || !now.Before(nextRefresh) {
			d.poll()
			width, height, ok := terminalSize(d.term.output)
			if !ok {
				return 0
			}
			lines := d.lines(width, height)
			decorate := d.page == "" && height >= 32 && width >= 45
			frame := statusFrame(lines, width, height, color)
			if decorate {
				frame = "\x1b[H" + menuLogo(color) + strings.TrimPrefix(frame, "\x1b[H")
			}
			if frame != previous {
				drawn, err := d.term.redraw(frame)
				if err != nil {
					return 0
				}
				if drawn {
					previous = frame
				} else {
					// A partial frame may have changed the screen. Redraw it when writable.
					previous = ""
				}
			}
			refresh = false
			nextRefresh = now.Add(500 * time.Millisecond)
			if d.active != nil {
				nextRefresh = now.Add(200 * time.Millisecond)
			}
		}

		wait := time.Until(nextRefresh)
		if keys.sequence != "" {
			wait = min(wait, time.Until(keys.deadline))
		}
		b, ready, err := d.term.read(max(0, wait))
		if err != nil {
			return 0
		}
		key := keys.expire(time.Now())
		if ready {
			if pressed := keys.feed(b, time.Now()); pressed != "" {
				key = pressed
			}
		}
		if key == "" {
			continue
		}
		if key == "q" {
			return 0
		}
		screen := d.term.generation
		if err := d.handle(key); err != nil {
			return configExit(err, output)
		}
		refresh = true
		if d.term.generation != screen {
			previous = ""
		}
	}
	return 0
}

func (d *dashboard) event(message string) {
	const capacity = 6
	if len(d.events) == capacity {
		copy(d.events, d.events[1:])
		d.events = d.events[:capacity-1]
	}
	d.events = append(d.events, time.Now().Format("15:04:05")+" "+message)
}

func (d *dashboard) feedback(message string, err error) {
	if err != nil {
		d.lastError = safeLine(err.Error())
		d.notice = message + " · 7 für Details"
	} else {
		d.notice = message
	}
	d.event(message)
}

func (d *dashboard) start(profile string) {
	if profile == "" {
		d.notice = "Zuerst ein Profil wählen oder einrichten."
		return
	}
	running, err := menuStart(d.ctx, d.profiles, profile)
	if err != nil {
		d.feedback("Start fehlgeschlagen", err)
		return
	}
	d.active = running
	d.status = runStatus{}
	d.feedback(profile+" startet.", nil)
}

func (d *dashboard) poll() {
	if d.active == nil {
		return
	}
	active := d.active
	next := active.status.snapshot()
	if next.source.Phase != d.status.source.Phase && next.source.Phase != "" {
		d.event("Quelle: " + sourcePhase(next.source.Phase))
	}
	if next.broker.Phase != d.status.broker.Phase && next.broker.Phase != "" {
		d.event("MQTT: " + brokerPhase(next.broker.Phase))
	}
	if !next.broker.LastPublish.IsZero() && d.status.broker.LastPublish.IsZero() {
		d.event("MQTT bestätigt ersten Snapshot.")
	}
	if next.source.Error != "" && next.source.Error != d.status.source.Error {
		d.lastError = safeLine(next.source.Error)
	}
	if next.broker.LastError != "" && next.broker.LastError != d.status.broker.LastError {
		d.lastError = safeLine(next.broker.LastError)
	}
	d.status = next

	select {
	case code := <-active.done:
		active.cancel()
		restart := d.restart
		d.active, d.stopping, d.restart = nil, false, false
		if code == 0 {
			d.feedback(active.name+" beendet.", nil)
		} else {
			message := active.log.read()
			if message == "" {
				message = "Quellenprofil und Startpfad prüfen."
			}
			d.feedback(fmt.Sprintf("%s beendet (Code %d).", active.name, code), errors.New(message))
		}
		if restart && d.ctx.Err() == nil {
			d.start(active.name)
		}
	default:
	}
}

func (d *dashboard) navigate(key string) (menuAction, string) {
	switch key {
	case "escape":
		d.page, d.cursor = "", 0
		return noMenuAction, ""
	case "?":
		if d.page == "help" {
			d.page = ""
		} else {
			d.page, d.cursor = "help", 0
		}
		return noMenuAction, ""
	case "up", "down":
		step := 1
		if key == "up" {
			step = -1
		}
		switch d.page {
		case "":
			d.focus = (d.focus + step + len(menuActions)) % len(menuActions)
		case "profiles":
			d.cursor = (d.cursor + step + len(d.names)) % len(d.names)
		default:
			d.cursor = max(0, d.cursor+step)
		}
		return noMenuAction, ""
	}

	action := d.focus
	if d.page != "" {
		if d.page == "profiles" && key == "enter" {
			profile := d.names[d.cursor]
			d.page, d.cursor = "", 0
			return noMenuAction, profile
		}
		return noMenuAction, ""
	}
	if key != "enter" {
		number, _ := strconv.Atoi(key)
		if number < 1 || number > len(menuActions) {
			return noMenuAction, ""
		}
		action, d.focus = number-1, number-1
	}

	return menuAction(action), ""
}

func (d *dashboard) handle(key string) error {
	action, profile := d.navigate(key)
	if profile != "" {
		d.selected = profile
		d.feedback("Ausgewählt: "+profile, nil)
	}
	switch action {
	case selectProfile:
		names, err := d.profiles.Names()
		if err != nil {
			d.feedback("Profile konnten nicht gelesen werden", err)
		} else if len(names) == 0 {
			d.notice = "Keine Profile vorhanden. Mit 2 einrichten."
		} else {
			d.page, d.names, d.cursor = "profiles", names, 0
			for i, name := range names {
				if name == d.selected {
					d.cursor = i
					break
				}
			}
		}
	case setupMenuProfile, checkMenuProfile:
		if action == checkMenuProfile && d.selected == "" {
			d.notice = "Zuerst ein Profil wählen oder einrichten."
			break
		}
		return d.prompt(action)
	case startMenuSource:
		if d.active == nil {
			d.start(d.selected)
		} else {
			d.notice = "Ein Lauf ist aktiv. Mit 5 zuerst stoppen."
		}
	case stopMenuSource, restartMenuSource:
		if d.active == nil {
			d.notice = "Kein Lauf aktiv. Mit 4 starten."
		} else if !d.stopping {
			d.stopping, d.restart = true, action == restartMenuSource
			d.feedback(d.active.name+" wird gestoppt …", nil)
			d.active.cancel()
		} else if action == stopMenuSource && d.restart {
			d.restart = false
			d.feedback("Geplanter Neustart abgebrochen.", nil)
		}
	case showDiagnostics:
		d.page, d.cursor = "diagnostics", 0
	}
	return nil
}

func (d *dashboard) prompt(action menuAction) error {
	if err := d.term.leave(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(d.ctx)
	p := newPrompts(ctx, d.term.input, terminalOutput{d.term.output})
	if action == setupMenuProfile {
		initial := d.selected
		if initial == "" {
			initial = "asmond"
		}
		p.wizard = true
		profile := p.text("Profilname (:cancel bricht ab)", initial)
		p.wizard = false
		var err error
		switch {
		case p.err != nil:
			err = p.err
		case d.active != nil && profile == d.active.name:
			err = errors.New("Aktives Profil vor dem Bearbeiten stoppen.")
		default:
			err = editProfile(p, d.profiles, profile)
		}
		switch {
		case errors.Is(err, errInputClosed), errors.Is(err, errSetupCancelled), errors.Is(err, errSetupBack):
			d.feedback("Einrichtung abgebrochen.", nil)
		case err != nil:
			d.feedback("Profil konnte nicht gespeichert werden", err)
		default:
			d.selected = profile
			d.feedback(profile+" gespeichert.", nil)
		}
	} else {
		result, err := menuCheck(p, d.profiles, d.selected)
		d.feedback(result, err)
	}
	cancel()
	if d.ctx.Err() != nil {
		return nil
	}
	return d.term.enter()
}

func menuCheck(p *prompts, profiles localstate.Profiles, name string) (string, error) {
	path, err := profiles.Lookup(name)
	if err != nil {
		return "Konfiguration ungültig", err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return "Konfiguration ungültig", err
	}
	printConfigCheck(p.out, cfg)
	if p.yes("MQTT-Anmeldung testen", false) {
		fmt.Fprintln(p.out, "Teste MQTT-Anmeldung …")
		if err := mqtt.Probe(p.ctx, cfg.Broker); err != nil {
			return "MQTT-Test fehlgeschlagen", err
		}
		return "MQTT-Anmeldung bestätigt.", nil
	}
	if p.err != nil && !errors.Is(p.err, errInputClosed) {
		return "Eingabe nicht erkannt", p.err
	}
	return "Konfiguration gültig (offline).", nil
}

func sourcePhase(phase string) string {
	switch phase {
	case "running":
		return "läuft"
	case "backoff":
		return "wartet auf Neustart"
	case "stopping":
		return "stoppt"
	case "exited":
		return "beendet"
	default:
		return "startet"
	}
}

func sourceDataLabel(data dataStatus) string {
	switch data.snapshot.State {
	case telemetry.Fresh:
		return fmt.Sprintf("%d/%d verfügbar", data.available, len(data.snapshot.Metrics))
	case telemetry.Stale:
		switch data.snapshot.Status {
		case "expired":
			return "abgelaufen"
		case "source_clock_ahead":
			return "Quelluhr geht vor"
		default:
			return "unverfügbar"
		}
	case telemetry.Waiting, "":
		return "wartet auf Messwerte"
	default:
		return "unverfügbar"
	}
}

func brokerPhase(phase string) string {
	switch phase {
	case "connected":
		return "verbunden"
	case "retrying":
		return "erneuter Versuch"
	default:
		return "verbindet"
	}
}

func menuLogo(color bool) string {
	var out strings.Builder
	writeLogo(&out, color, "\x1b[K\r\n")
	return out.String()
}

func (d *dashboard) lines(width, height int) []string {
	lines := []string{"pipej " + version}
	if d.page != "" {
		return d.subpage(lines, width, height)
	}
	selected, active, source, broker, data := d.selected, "–", "inaktiv", "inaktiv", "–"
	if selected == "" {
		selected = "–"
	}
	if d.active != nil {
		active = d.active.name
		source = sourcePhase(d.status.source.Phase)
		if d.stopping {
			source = "stoppt"
		}
		broker = brokerPhase(d.status.broker.Phase)
		data = sourceDataLabel(d.status.data(time.Now()))
	}
	lines = append(lines, "Ausgewählt: "+selected, "Aktiver Lauf: "+active, "Quelle: "+source,
		"Daten: "+data, "MQTT: "+broker, "Letzter PUBACK: "+statusTime(d.status.broker.LastPublish))
	if height >= 19 {
		lines = append(lines, "")
	}
	if height < 10 {
		lines = lines[:min(len(lines), max(1, height-3))]
	}
	room := max(1, height-len(lines)-3)
	top, end := visibleRange(len(menuActions), d.focus, room)
	for i := top; i < end; i++ {
		lines = append(lines, selectionLine(i == d.focus, fmt.Sprintf("%d %s", i+1, menuActions[i].title)))
	}
	lines = append(lines, d.notice)
	lines = append(lines, menuActions[d.focus].help, "↑↓ · Enter · 1–7 · ? Hilfe · q Ende")
	return lines
}

func (d *dashboard) subpage(lines []string, width, height int) []string {
	switch d.page {
	case "profiles":
		lines = append(lines, "Gespeicherte Profile")
		top, end := visibleRange(len(d.names), d.cursor, max(1, height-3))
		for i := top; i < end; i++ {
			lines = append(lines, selectionLine(i == d.cursor, d.names[i]))
		}
		return append(lines, "↑↓ · Enter wählen · Esc zurück")
	}
	var content []string
	if d.page == "help" {
		lines = append(lines, "Hilfe · "+menuActions[d.focus].title)
		content = []string{
			menuActions[d.focus].help,
			"",
			"↑↓ bewegt die Auswahl. Enter führt aus.",
			"1 bis 7 führen Menüaktionen direkt aus.",
			"Ausgewählt ist das Profil für den nächsten Start.",
			"Stoppen und Neustart betreffen den aktiven Lauf.",
			"PUBACK bestätigt den Snapshot beim Broker.",
			"Daten zeigt, ob die Messwerte noch gültig sind.",
			"Diagnose zeigt Fehler, Zähler und Ereignisse.",
			"Beim Beenden stoppt pipej seinen aktiven Lauf.",
		}
	} else {
		lines = append(lines, "Diagnose")
		s := d.status
		var data dataStatus
		if d.active != nil {
			data = s.data(time.Now())
		}
		content = append(content, fmt.Sprintf("Metriken verfügbar: %d/%d", data.available, len(data.snapshot.Metrics)),
			fmt.Sprintf("Empfangen: %d · verworfen: %d", s.received, s.rejected),
			fmt.Sprintf("Snapshots bestätigt: %d", s.broker.Published),
			"Letzter Datensatz: "+statusTime(s.lastInput), "Letzter PUBACK: "+statusTime(s.broker.LastPublish),
			fmt.Sprintf("MQTT Versuche: %d · Abbrüche: %d", s.broker.Attempts, s.broker.Disconnects),
			fmt.Sprintf("Quellen-Neustarts: %d", s.source.Restarts))
		if d.active != nil {
			content = append(content, "Transport: "+s.source.Transport)
			if !s.started.IsZero() {
				content = append(content, "Laufzeit: "+time.Since(s.started).Truncate(time.Second).String())
			}
		}
		if d.lastError != "" {
			content = append(content, "", "Letzter Fehler", d.lastError)
		}
		content = append(content, "", "Letzte Ereignisse")
		for i := len(d.events) - 1; i >= 0; i-- {
			content = append(content, d.events[i])
		}
	}
	content = wrapLines(content, max(1, width-1))
	room := max(1, height-3)
	d.cursor = min(d.cursor, max(0, len(content)-room))
	lines = append(lines, content[d.cursor:min(len(content), d.cursor+room)]...)
	return append(lines, "↑↓ scrollen · Esc zurück · q Ende")
}

func visibleRange(count, focus, room int) (start, end int) {
	start = min(max(0, focus-room+1), max(0, count-room))
	return start, min(count, start+room)
}

func selectionLine(selected bool, text string) string {
	if selected {
		return "> " + text
	}
	return "  " + text
}

func wrapLines(lines []string, width int) []string {
	var wrapped []string
	for _, line := range lines {
		chars := []rune(line)
		for len(chars) > width {
			end := width
			for i := width; i > 0; i-- {
				if chars[i] == ' ' {
					end = i
					break
				}
			}
			wrapped = append(wrapped, string(chars[:end]))
			chars = chars[end:]
			if chars[0] == ' ' {
				chars = chars[1:]
			}
		}
		wrapped = append(wrapped, string(chars))
	}
	return wrapped
}
