package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFootprint(t *testing.T) {
	if os.Getenv("PIPEJ_TEST_MEASURE") != "1" {
		t.Skip("set PIPEJ_TEST_MEASURE=1 for the bounded macOS footprint run")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("this measurement uses macOS ps units")
	}
	f := fixture(t, testTools(t), false)
	broker := f.startBroker(t)
	bridge := f.genericBridge(t, "")
	o := f.watch(t, snapshotTopic(genericID))
	o.want(t, "connected bridge", func(e event) bool { return e.topic == snapshotTopic(genericID) })
	measure(t, "bridge idle", bridge, 15*time.Second, 0)
	measure(t, "bridge regular", bridge, 20*time.Second, time.Second)
	broker.stop(t, syscall.SIGTERM)
	measure(t, "bridge network outage", bridge, 90*time.Second, 100*time.Millisecond)
	bridge.stop(t, syscall.SIGTERM)

	asmond, python := os.Getenv("PIPEJ_TEST_ASMOND"), os.Getenv("PIPEJ_TEST_PYTHON")
	if filepath.IsAbs(asmond) && filepath.IsAbs(python) {
		recorder := startChild(t, python, "-B", "guarded_follow.py", asmond, t.TempDir(), "--record-seconds", "25")
		time.Sleep(time.Second)
		measure(t, "guarded Asmond mock recorder", recorder, 20*time.Second, 0)
		recorder.wait(t)
		if recorder.err != nil {
			t.Fatalf("guarded recorder: %s", recorder.log.String())
		}
	}
}

func measure(t *testing.T, name string, c *child, length, interval time.Duration) {
	t.Helper()
	pid := c.cmd.Process.Pid
	startCPU, startRSS := stats(t, pid)
	low, high := startRSS, startRSS
	start := time.Now()
	stop := time.NewTimer(length)
	defer stop.Stop()
	sample := time.NewTicker(time.Second)
	defer sample.Stop()
	var updates <-chan time.Time
	if interval != 0 {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		updates = ticker.C
	}
	count := 0
	for {
		select {
		case <-stop.C:
			lastCPU, lastRSS := stats(t, pid)
			low, high = min(low, lastRSS), max(high, lastRSS)
			elapsed := time.Since(start).Seconds()
			t.Logf("%s: %.2fs, %d input frames, CPU %.3f%% of a core, RSS %d–%d KiB (end %d), %d log bytes",
				name, elapsed, count, 100*(lastCPU-startCPU)/elapsed, low, high, lastRSS, len(c.log.String()))
			return
		case stamp := <-updates:
			c.write(t, genericLine(stamp, true))
			count++
		case <-sample.C:
			_, rss := stats(t, pid)
			low, high = min(low, rss), max(high, rss)
		case <-c.done:
			t.Fatalf("%s exited during measurement: %s", name, c.log.String())
		}
	}
}

func stats(t *testing.T, pid int) (cpu float64, rss int) {
	t.Helper()
	out, err := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "rss=,time=").Output()
	if err != nil {
		t.Fatal(err)
	}
	values := strings.Fields(string(out))
	if len(values) != 2 {
		t.Fatalf("unexpected ps result for test PID: %q", out)
	}
	rss, err = strconv.Atoi(values[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, unit := range strings.Split(values[1], ":") {
		value, err := strconv.ParseFloat(unit, 64)
		if err != nil {
			t.Fatal(fmt.Errorf("ps CPU field: %w", err))
		}
		cpu = 60*cpu + value
	}
	return cpu, rss
}
