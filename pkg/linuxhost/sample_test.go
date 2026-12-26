package linuxhost

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const (
	beforeLine = "cpu  100 10 90 10 50 4 1 8 0 0\ncpu0 200\n"
	afterLine  = "cpu  110 20 110 50 60 8 2 13 10 10\n"
	meminfo    = "MemTotal: 8000 kB\nMemFree: 100 kB\nMemAvailable:  2000 kB\n"
)

type snapshots struct {
	reads  int
	lines  []string
	memory string
}

func (s *snapshots) Open(name string) (fs.File, error) {
	var data string
	switch name {
	case "stat":
		data = s.lines[s.reads]
		s.reads++
	case "meminfo":
		data = s.memory
	default:
		return nil, fs.ErrNotExist
	}
	return fstest.MapFS{name: &fstest.MapFile{Data: []byte(data)}}.Open(name)
}

func TestObserve(t *testing.T) {
	proc := &snapshots{lines: []string{beforeLine, afterLine}, memory: meminfo}
	got, err := observe(context.Background(), proc, "api", MinInterval)
	if err != nil {
		t.Fatal(err)
	}
	// 50 busy ticks, 40 idle, 10 iowait. Do not count the guest ticks twice.
	if got.Service != "api" || got.CPUPercent != 50 || got.MemoryPercent != 75 ||
		got.Start.Location() != time.UTC || got.End.Location() != time.UTC || !got.validInterval() {
		t.Fatalf("unexpected sample: %+v", got)
	}
}

func TestFailuresDuringObservation(t *testing.T) {
	for _, lines := range [][]string{
		{"bad\n"}, {beforeLine, "bad\n"}, {beforeLine, beforeLine}, {beforeLine, afterLine},
	} {
		got, err := observe(context.Background(), &snapshots{lines: lines}, "api", time.Millisecond)
		if err == nil || got != (SampleResult{}) {
			t.Fatalf("unexpected result: %+v %v", got, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := observe(ctx, &snapshots{lines: []string{beforeLine}}, "api", MaxInterval)
	if !errors.Is(err, context.Canceled) || got != (SampleResult{}) {
		t.Fatal("canceled observation returned data")
	}
}

func TestSampleGuards(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Sample(ctx, "api", MinInterval); !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancellation")
	}
	for _, input := range []struct {
		service  string
		interval time.Duration
	}{
		{"bad service", MinInterval}, {"api", MinInterval - 1}, {"api", MaxInterval + 1},
	} {
		if _, err := Sample(context.Background(), input.service, input.interval); err == nil {
			t.Fatal("invalid sampling options")
		}
	}
	if runtime.GOOS != "linux" {
		if _, err := Sample(context.Background(), "api", MinInterval); err == nil || !strings.Contains(err.Error(), "Linux") {
			t.Fatal("unexpected non-Linux behavior")
		}
	}
}

func TestCPU(t *testing.T) {
	if _, err := readCPU(fstest.MapFS{}); !errors.Is(err, errCPU) {
		t.Fatal("expected stat read failure")
	}
	for _, line := range []string{
		"cpu0 1 2 3 4 5 6 7 8\n", "cpu 1 2 3 4\n", "cpu 1 2 3 4 5 secret 7 8\n",
		"cpu 1 2 3 4 5 6 7 8" + strings.Repeat(" ", 1100) + "\n",
	} {
		if _, err := readCPU(&snapshots{lines: []string{line}}); !errors.Is(err, errCPU) {
			t.Fatal("expected malformed aggregate to fail")
		}
	}
	for _, tc := range []struct {
		a, b counters
		want int
	}{
		{counters{}, counters{3: 100}, 0},
		{counters{}, counters{2: math.MaxUint64}, 100},
		{counters{}, counters{0: 1, 3: 199}, 1},
		{counters{}, counters{0: 1, 4: 2}, 33},
		{counters{4: 1}, counters{0: 10}, -1},
		{counters{}, counters{}, -1},
		{counters{}, counters{0: math.MaxUint64, 1: 1}, -1},
	} {
		v, err := busyPercent(tc.a, tc.b)
		if tc.want < 0 {
			if !errors.Is(err, errCPU) {
				t.Fatal("expected invalid delta")
			}
		} else if v != tc.want || err != nil {
			t.Fatalf("got %d (%v), want %d", v, err, tc.want)
		}
	}
}

func TestMemory(t *testing.T) {
	if _, err := readMemory(fstest.MapFS{}); !errors.Is(err, errMemory) {
		t.Fatal("expected meminfo read failure")
	}
	for _, data := range []string{
		"MemTotal: 1 kB\n", "MemAvailable: 1 kB\n",
		"MemTotal: 0 kB\nMemAvailable: 0 kB\n",
		"MemTotal: 1 kB\nMemAvailable: 2 kB\n",
		"MemTotal: secret kB\nMemAvailable: 0 kB\n",
		"MemTotal: 1 GB\nMemAvailable: 0 kB\n",
		meminfo + "MemAvailable: 0 kB\n", meminfo + strings.Repeat("x", MaxBytes),
	} {
		if _, err := readMemory(&snapshots{memory: data}); !errors.Is(err, errMemory) {
			t.Fatal("expected invalid memory input")
		}
	}
}
