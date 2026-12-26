package linuxhost

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"math/bits"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var (
	errCPU    = errors.New("linuxhost: invalid or unavailable aggregate CPU counters")
	errMemory = errors.New("linuxhost: invalid or unavailable MemTotal or MemAvailable")
)

// Sample reads only /proc/stat and /proc/meminfo on Linux. The service
// label must identify the deployment served by this host. A container may
// see host totals rather than its own cgroup limits.
func Sample(ctx context.Context, service string, interval time.Duration) (SampleResult, error) {
	if err := ctx.Err(); err != nil {
		return SampleResult{}, err
	}
	if !serviceName.MatchString(service) || interval < MinInterval || interval > MaxInterval {
		return SampleResult{}, errors.New("linuxhost: expected a service and a 100ms to 30s interval")
	}
	if runtime.GOOS != "linux" {
		return SampleResult{}, errors.New("linuxhost: live sampling requires Linux, use an exported snapshot on this platform")
	}
	return observe(ctx, os.DirFS("/proc"), service, interval)
}

func observe(ctx context.Context, proc fs.FS, service string, interval time.Duration) (SampleResult, error) {
	start := time.Now().UTC()
	before, err := readCPU(proc)
	if err != nil {
		return SampleResult{}, err
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return SampleResult{}, ctx.Err()
	case <-timer.C:
	}
	after, err := readCPU(proc)
	if err != nil {
		return SampleResult{}, err
	}
	cpu, err := busyPercent(before, after)
	if err != nil {
		return SampleResult{}, err
	}
	memory, err := readMemory(proc)
	if err != nil {
		return SampleResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return SampleResult{}, err
	}
	result := SampleResult{
		Service: service, Start: start, End: time.Now().UTC(),
		CPUPercent: cpu, MemoryPercent: memory,
	}
	if !result.validInterval() {
		return SampleResult{}, errSnapshot
	}
	return result, nil
}

// user, nice, system, idle, iowait, irq, softirq, steal. Guest time is
// already included in user/nice. Only the first line contains host totals.
type counters [8]uint64

func readCPU(proc fs.FS) (counters, error) {
	f, err := proc.Open("stat")
	if err != nil {
		return counters{}, errCPU
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(io.LimitReader(f, 1024), 1024).ReadString('\n')
	if err != nil || len(line) > 1024 {
		return counters{}, errCPU
	}
	fields := strings.Fields(line)
	var c counters
	if len(fields) < len(c)+1 || fields[0] != "cpu" {
		return counters{}, errCPU
	}
	for i := range c {
		c[i], err = strconv.ParseUint(fields[i+1], 10, 64)
		if err != nil {
			return counters{}, errCPU
		}
	}
	return c, nil
}

func busyPercent(before, after counters) (int, error) {
	var total, busy uint64
	for i, v := range after {
		// Linux iowait may decrease. Discard such an interval instead
		// of inventing a utilization from a reset or wrapped counter.
		if v < before[i] {
			return 0, errCPU
		}
		delta := v - before[i]
		sum, overflow := bits.Add64(total, delta, 0)
		if overflow != 0 {
			return 0, errCPU
		}
		total = sum
		if i != 3 && i != 4 {
			busy += delta
		}
	}
	if total == 0 {
		return 0, errCPU
	}
	return percent(busy, total), nil
}

func readMemory(proc fs.FS) (int, error) {
	f, err := proc.Open("meminfo")
	if err != nil {
		return 0, errMemory
	}
	defer f.Close()
	r := &io.LimitedReader{R: f, N: MaxBytes + 1}
	sc := bufio.NewScanner(r)
	values := make(map[string]uint64)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 || (fields[0] != "MemTotal:" && fields[0] != "MemAvailable:") {
			continue
		}
		if _, seen := values[fields[0]]; seen || len(fields) != 3 || fields[2] != "kB" {
			return 0, errMemory
		}
		n, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0, errMemory
		}
		values[fields[0]] = n
	}
	total, available := values["MemTotal:"], values["MemAvailable:"]
	if sc.Err() != nil || r.N == 0 || len(values) != 2 || total == 0 || available > total {
		return 0, errMemory
	}
	return percent(total-available, total), nil
}

// Calculate a rounded percentage without overflowing 64-bit counters.
// Both callers ensure 0 <= used <= total and total > 0.
func percent(used, total uint64) int {
	hi, lo := bits.Mul64(used, 100)
	q, rem := bits.Div64(hi, lo, total)
	if rem >= total-rem {
		q++
	}
	return int(q)
}
