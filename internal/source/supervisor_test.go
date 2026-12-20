package source

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"pipej/internal/config"
)

func TestSourceFixture(t *testing.T) {
	for i, arg := range os.Args {
		if arg != "pipej-source-fixture" || i+1 == len(os.Args) {
			continue
		}
		switch os.Args[i+1] {
		case "empty":
			os.Exit(0)
		case "marker-fail":
			fmt.Fprintln(os.Stdout, `{"state":"ended"}`)
			os.Exit(1)
		case "crash":
			os.Exit(3)
		case "partial":
			fmt.Fprint(os.Stdout, `{"incomplete":`)
			os.Exit(0)
		case "reject", "fail":
			fmt.Fprintln(os.Stdout, `{"state":"error"}`)
			if os.Args[i+1] == "reject" {
				os.Exit(2)
			}
			os.Exit(1)
		case "slow-stop":
			term := make(chan os.Signal, 1)
			signal.Notify(term, syscall.SIGTERM)
			fmt.Fprintln(os.Stdout, `{"value":42}`)
			<-term
			time.Sleep(3200 * time.Millisecond)
			os.Exit(0)
		case "clean":
			fmt.Fprintln(os.Stdout, `{"value":42}`)
			os.Exit(0)
		case "inherited-pipe":
			child := exec.Command(os.Args[0], fixtureArgs("silent")...)
			child.Stdout = os.Stdout
			if child.Start() != nil {
				os.Exit(3)
			}
			fmt.Fprintln(os.Stdout, child.Process.Pid)
			os.Exit(0)
		case "silent":
			time.Sleep(time.Minute)
			os.Exit(0)
		case "block":
			fmt.Fprintln(os.Stdout, os.Getpid())
			time.Sleep(time.Minute)
			os.Exit(0)
		}
	}
}

func fixtureArgs(mode string) []string {
	return []string{"-test.run=^TestSourceFixture$", "pipej-source-fixture", mode}
}

func fixtureExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestManagedCleanEOF(t *testing.T) {
	p, err := Prepare(config.Config{Profile: "generic", Launch: &config.Launch{Kind: "command", Executable: fixtureExecutable(t), Args: fixtureArgs("clean")}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var frame string
	err = p.Run(t.Context(), func(raw []byte, _ time.Time) (FrameState, error) {
		frame = string(raw)
		return Observation, nil
	}, func(Status) {})
	if err != nil || frame != `{"value":42}` {
		t.Fatalf("clean source: %q, %v", frame, err)
	}
}

func TestManagedCrashStopsAfterBudget(t *testing.T) {
	p, err := Prepare(config.Config{Profile: "generic", Launch: &config.Launch{Kind: "command", Executable: fixtureExecutable(t), Args: fixtureArgs("crash")}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var attempts int
	err = p.Run(ctx, func([]byte, time.Time) (FrameState, error) { return Observation, nil }, func(status Status) {
		if status.Phase == "starting" {
			attempts++
		}
	})
	if err == nil || !strings.Contains(err.Error(), "restart limit") || attempts != 4 {
		t.Fatalf("crash handling: %d attempts, %v", attempts, err)
	}
}

func TestManagedCancellationPreservesOtherProcess(t *testing.T) {
	exe := fixtureExecutable(t)
	other, err := startChild(exe, fixtureArgs("block"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.stop()
	p, err := Prepare(config.Config{Profile: "generic", Launch: &config.Launch{Kind: "command", Executable: exe, Args: fixtureArgs("block")}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	var pid int
	err = p.Run(ctx, func(raw []byte, _ time.Time) (FrameState, error) {
		_, err := fmt.Sscan(string(raw), &pid)
		cancel()
		return Observation, err
	}, func(Status) {})
	if err != nil || pid == 0 || syscall.Kill(pid, 0) != syscall.ESRCH || syscall.Kill(other.cmd.Process.Pid, 0) != nil {
		t.Fatalf("cancellation did not isolate the owned process: pid=%d, error=%v", pid, err)
	}
}

func TestManagedExitClosesDescendantPipe(t *testing.T) {
	p, err := Prepare(config.Config{Profile: "generic", Launch: &config.Launch{Kind: "command", Executable: fixtureExecutable(t), Args: fixtureArgs("inherited-pipe")}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var pid int
	err = p.Run(ctx, func(raw []byte, _ time.Time) (FrameState, error) {
		_, err := fmt.Sscan(string(raw), &pid)
		return Observation, err
	}, func(Status) {})
	if err != nil || pid == 0 || ctx.Err() != nil {
		t.Fatalf("child retaining stdout blocked normal completion: pid=%d, error=%v", pid, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) != syscall.ESRCH {
		t.Fatal("descendant of the exited process is still present")
	}
}

func TestSourceCompletionContracts(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		fallback   bool
		terminal   FrameState
		want       string
	}{
		{"empty generic", "empty", false, Observation, ""},
		{"generic partial line", "partial", false, Observation, "incomplete"},
		{"generic crash", "crash", false, Observation, "unexpectedly"},
		{"command normal end", "clean", false, Completed, ""},
		{"command clean stop", "clean", false, Stopped, ""},
		{"command failed after marker", "marker-fail", false, Completed, "source did not exit successfully"},
		{"command blocked after marker", "block", false, Completed, "source did not exit successfully"},
		{"command error marker", "fail", false, Failed, "managed source reported an error"},
		{"fallback normal end", "clean", true, Completed, ""},
		{"fallback failed follower", "marker-fail", true, Completed, "follower did not exit successfully"},
		{"fallback no marker", "empty", true, Observation, "without an end marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe := fixtureExecutable(t)
			var recorder *child
			if tc.fallback {
				var err error
				recorder, err = startChild(exe, fixtureArgs("empty"), false)
				if err != nil {
					t.Fatal(err)
				}
				defer recorder.stop()
			}
			proc, err := startChild(exe, fixtureArgs(tc.mode), true)
			if err != nil {
				t.Fatal(err)
			}
			out := readOutput(t.Context(), proc, recorder, outputPolicy{startup: 4 * time.Second},
				func([]byte, time.Time) (FrameState, error) { return tc.terminal, nil }, func() {}, func() {})
			if tc.want == "" && out.err != nil || tc.want != "" && (out.err == nil || !strings.Contains(out.err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", out.err, tc.want)
			}
		})
	}
}

func TestSourceStabilityTracksCadence(t *testing.T) {
	var stable stablePeriod
	start := time.Now()
	const idle = 3 * time.Minute
	for elapsed := time.Duration(0); elapsed <= stableRun; elapsed += time.Minute {
		if got := stable.observe(start.Add(elapsed), idle); got != (elapsed == stableRun) {
			t.Fatalf("stability at %s: %v", elapsed, got)
		}
	}
	if stable.observe(start.Add(stableRun+idle+time.Minute), idle) {
		t.Fatal("an isolated observation after a long gap established stability")
	}
}
