package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"pipej/internal/config"
	"pipej/internal/mqtt"
)

func runConfigCommand(command string, args []string, input io.Reader, out, stderr io.Writer) int {
	flags := flag.NewFlagSet(name+" "+command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if err := flags.Parse(args); err != nil || flags.NArg() > 1 || (flags.NArg() == 1 && flags.Arg(0) == "") {
		fmt.Fprintf(stderr, "Usage: %s %s [FILE or PROFILE]\n", name, command)
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	path, err := configPath(flags.Arg(0))
	if err != nil {
		return configExit(err, stderr)
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 2
	}
	switch command {
	case "sample":
		return checkSample(cfg, input, out, stderr)
	case "probe":
		return probeBroker(cfg, out, stderr)
	}
	printConfigCheck(out, cfg)
	return 0
}

func sourceMode(mock bool) string {
	if mock {
		return "mock"
	}
	return "live"
}

func printConfigCheck(out io.Writer, cfg config.Config) {
	transport := "TLS"
	if cfg.Broker.TLS == nil {
		transport = "local plaintext"
	}
	fmt.Fprintf(out, "Configuration OK (offline)\nProfile: %s (%s)\nMetrics: %d\nMQTT: %s\n", cfg.Profile, sourceMode(cfg.Mock), len(cfg.Source.Definitions()), transport)
	printACL(out, mqtt.NewLayout(cfg, version))
}

func printACL(out io.Writer, layout mqtt.Layout) {
	fmt.Fprintf(out, "publish %s\n", layout.SnapshotTopic)
	if layout.DiscoveryTopic != "" {
		fmt.Fprintf(out, "publish %s\nsubscribe %s\n", layout.DiscoveryTopic, layout.StatusTopic)
	}
}
