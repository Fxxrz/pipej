package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"pipej/internal/config"
	"pipej/internal/jsonl"
	"pipej/internal/mqtt"
	"pipej/internal/profile"
	"pipej/internal/telemetry"
)

const (
	name    = "pipej"
	version = "0.1.0"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, input io.Reader, out, stderr io.Writer) int {
	if len(args) == 0 && interactive(input, stderr) {
		return runMenu(input, stderr)
	}
	if len(args) > 0 {
		switch args[0] {
		case "check", "sample", "probe":
			return runConfigCommand(args[0], args[1:], input, out, stderr)
		case "start":
			return runStart(args[1:], stderr)
		case "setup":
			return runSetup(args[1:], input, stderr)
		case "sources":
			return runProfiles(args[1:], out, stderr)
		case "import":
			return runImport(args[1:], stderr)
		case "version":
			if len(args) == 1 {
				fmt.Fprintln(out, version)
				return 0
			}
		}
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	// Flag parsing errors can echo arguments, so use a fixed diagnostic.
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "JSON configuration file")
	check := flags.Bool("check-config", false, "validate configuration and print scoped topics")
	monitor := flags.Bool("monitor", false, "show live status in the terminal")
	showVersion := flags.Bool("version", false, "print development version")
	usage := func() {
		fmt.Fprintf(stderr, "Usage: %s -config FILE [-check-config | -monitor] | -version | -help\n       %s (check | sample | probe) [FILE or PROFILE] | start PROFILE [--monitor]\n       %s setup [PROFILE] | sources | import FILE PROFILE | version\n", name, name, name)
	}
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		if errors.Is(err, flag.ErrHelp) {
			printLogo(stderr)
			fmt.Fprintln(stderr)
			usage()
			return 0
		}
		usage()
		return 2
	}
	if *showVersion && *path == "" && !*check && !*monitor {
		fmt.Fprintln(out, version)
		return 0
	}
	if *path == "" || *showVersion || (*check && *monitor) {
		usage()
		return 2
	}
	var screen *os.File
	if *monitor {
		screen, _ = stderr.(*os.File)
		if !supportsStatusView(screen) {
			fmt.Fprintln(stderr, name+": -monitor requires an ANSI terminal on stderr")
			return 2
		}
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 2
	}
	layout := mqtt.NewLayout(cfg, version)
	if *check {
		printACL(out, layout)
		return 0
	}
	ctx, cancel := signalContext(screen != nil)
	defer cancel()
	return serve(ctx, cfg, input, screen, stderr, false, nil)
}

func readSource(ctx context.Context, input io.Reader, source profile.Source, store *telemetry.Store, diag *bridgeStatus) error {
	reader := jsonl.NewReader(input)
	for line := uint64(1); ctx.Err() == nil; line++ {
		raw, err := reader.Read()
		if err == io.EOF {
			store.End(telemetry.EOF)
			return nil
		}
		var obs telemetry.Observation
		at := time.Now()
		if err == nil {
			obs, err = readObservation(source, raw, at)
		}
		if err != nil {
			diag.recordInput(at, true)
			store.End(telemetry.Failed)
			return fmt.Errorf("stdin line %d: %w", line, err)
		}
		diag.recordInput(at, !store.Apply(obs))
		switch obs.State {
		case telemetry.Failed:
			return errors.New("source reported an error")
		case telemetry.Ended, telemetry.Stopped:
			return nil
		}
	}
	return nil
}
