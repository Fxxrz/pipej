package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"pipej/internal/config"
	"pipej/internal/localstate"
)

func configPath(arg string) (string, error) {
	if strings.Contains(arg, "/") || strings.HasSuffix(arg, ".json") {
		return arg, nil
	}
	profiles, err := localstate.UserProfiles()
	if err != nil {
		return "", err
	}
	return profiles.Lookup(arg)
}

func runProfiles(args []string, out, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "Usage: pipej sources")
		return 2
	}
	profiles, err := localstate.UserProfiles()
	if err != nil {
		return configExit(err, stderr)
	}
	names, err := profiles.Names()
	if err != nil {
		return configExit(err, stderr)
	}
	for _, name := range names {
		fmt.Fprintln(out, name)
	}
	return 0
}

func runImport(args []string, stderr io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(stderr, "Usage: pipej import FILE PROFILE")
		return 2
	}
	profiles, err := localstate.UserProfiles()
	if err != nil {
		return configExit(err, stderr)
	}
	doc, err := config.Read(args[0])
	if err == nil {
		err = localstate.ResolveImportPaths(&doc)
	}
	if err == nil {
		err = profiles.Save(args[1], doc, nil)
	}
	return configExit(err, stderr)
}

func configExit(err error, stderr io.Writer) int {
	if err != nil && !errors.Is(err, errInputClosed) && !errors.Is(err, errSetupCancelled) {
		fmt.Fprintln(stderr, "pipej:", safeLine(err.Error()))
		return 2
	}
	return 0
}

func runSetup(args []string, input io.Reader, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stderr, "Usage: pipej setup [PROFILE] (requires a terminal)")
		return 0
	}
	if len(args) > 1 || !interactive(input, stderr) {
		fmt.Fprintln(stderr, "Usage: pipej setup [PROFILE] (requires a terminal)")
		return 2
	}
	stderr = terminalOutput{stderr.(*os.File)}
	profiles, err := localstate.UserProfiles()
	if err != nil {
		return configExit(err, stderr)
	}
	ctx, cancel := signalContext(true)
	defer cancel()
	p := newPrompts(ctx, input, stderr)
	profile := ""
	if len(args) == 1 {
		profile = args[0]
	}
	return configExit(editProfile(p, profiles, profile), stderr)
}

func editProfile(p *prompts, profiles localstate.Profiles, name string) error {
	if name == "" {
		name = p.text("Profile name", "asmond")
	}
	if p.err != nil {
		return p.err
	}
	path, err := profiles.Path(name)
	if err != nil {
		return err
	}
	var previous *config.Document
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		doc, err := profiles.Read(name)
		if err != nil {
			return err
		}
		previous = &doc
	}
	return setupProfile(p, profiles, name, previous)
}

type lastMessage struct {
	mu   sync.Mutex
	text string
}

func (l *lastMessage) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = safeLine(strings.TrimSpace(string(data[:min(len(data), 512)])))
	return len(data), nil
}

func (l *lastMessage) read() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text
}

type menuRun struct {
	name   string
	cancel context.CancelFunc
	done   chan int
	log    lastMessage
	status bridgeStatus
}

func (r *menuRun) stop() {
	r.cancel()
	<-r.done
}

func menuStart(ctx context.Context, profiles localstate.Profiles, name string) (*menuRun, error) {
	path, err := profiles.Lookup(name)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, err
	}
	if cfg.Launch == nil {
		return nil, errors.New("this profile reads stdin; use pipej -config FILE in its input pipeline")
	}
	ctx, cancel := context.WithCancel(ctx)
	r := &menuRun{name: name, cancel: cancel, done: make(chan int, 1)}
	go func() { r.done <- serve(ctx, cfg, nil, nil, &r.log, true, &r.status) }()
	return r, nil
}
