package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"pipej/internal/config"
	"pipej/internal/jsonl"
	"pipej/internal/mqtt"
	"pipej/internal/profile"
	"pipej/internal/telemetry"
)

func readObservation(source profile.Source, raw []byte, received time.Time) (telemetry.Observation, error) {
	root, err := jsonl.Object(raw)
	if err != nil {
		return telemetry.Observation{}, err
	}
	return source.Read(root, received)
}

func checkSample(cfg config.Config, input io.Reader, out, stderr io.Writer) int {
	raw, err := jsonl.NewReader(input).Read()
	if errors.Is(err, io.EOF) {
		err = errors.New("expected one complete JSONL line on stdin")
	}
	var obs telemetry.Observation
	received := time.Now()
	if err == nil {
		obs, err = readObservation(cfg.Source, raw, received)
	}
	if err != nil {
		fmt.Fprintln(stderr, name+": stdin line 1:", err)
		return 1
	}
	defs := cfg.Source.Definitions()
	store := telemetry.NewStore(defs, cfg.Source.Basis(), cfg.Mock)
	store.Apply(obs)
	snapshot := store.Snapshot(received)
	fmt.Fprintf(out, "Profile: %s (%s)\nSource: %s\n", cfg.Profile, sourceMode(cfg.Mock), sourceStatus(snapshot))
	fmt.Fprintln(out, "METRIC\tTYPE\tMAPPING\tAVAILABILITY")
	available := 0
	for _, def := range defs {
		metric := snapshot.Metrics[def.ID]
		mapping := obs.Readings[def.ID].Status
		if mapping == "" {
			mapping = "not_evaluated"
		}
		availability := metric.Status
		if metric.Available {
			available++
			availability = "available"
		}
		fmt.Fprintf(out, "%s\t%s\t%s\t%s\n", def.ID, def.Kind, mapping, availability)
	}
	fmt.Fprintf(out, "Available: %d/%d\n", available, len(defs))
	if available != len(defs) {
		return 1
	}
	return 0
}

func sourceStatus(snapshot telemetry.Snapshot) string {
	if snapshot.Status != "" {
		return fmt.Sprintf("%s (%s)", snapshot.State, snapshot.Status)
	}
	return string(snapshot.State)
}

func probeBroker(cfg config.Config, out, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := mqtt.Probe(ctx, cfg.Broker); err != nil {
		fmt.Fprintln(stderr, name+":", err)
		return 1
	}
	transport := "TLS verified"
	if cfg.Broker.TLS == nil {
		transport = "local plaintext"
	}
	fmt.Fprintf(out, "MQTT CONNECT accepted (%s)\nTopics required by the live bridge (ACLs untested)\n", transport)
	printACL(out, mqtt.NewLayout(cfg, version))
	return 0
}
