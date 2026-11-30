package main

import (
	"context"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"

	"felis.lolicon.best/internal/nodecontrol"
)

type hostIOSampler struct {
	mu        sync.Mutex
	nodeName  func() string
	diskstats string
	pressure  string
	mountinfo string
	dataDir   string
	hasPrev   bool
	prevOps   uint64
	prevWait  uint64
}

func newHostIOSampler(nodeName func() string) *hostIOSampler {
	return &hostIOSampler{
		nodeName:  nodeName,
		diskstats: "/proc/diskstats",
		pressure:  "/proc/pressure/io",
		mountinfo: "/proc/self/mountinfo",
		dataDir:   "/var/lib",
	}
}

func (s *hostIOSampler) sample(_ context.Context) ([]nodecontrol.NodeIO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pressurePct := s.readPressure()
	latencyMs := s.readLatency()
	if latencyMs == nil && pressurePct == nil {
		return []nodecontrol.NodeIO{}, nil
	}

	name := s.nodeName()
	if name == "" {
		name = "localhost"
	}
	return []nodecontrol.NodeIO{{
		Node:        name,
		LatencyMs:   latencyMs,
		PressurePct: pressurePct,
	}}, nil
}

func (s *hostIOSampler) readPressure() *float64 {
	raw, err := os.ReadFile(s.pressure)
	if err != nil {
		return nil
	}
	v, ok := parseIOPressure(string(raw))
	if !ok {
		return nil
	}
	return &v
}

func (s *hostIOSampler) readLatency() *float64 {
	var majorMinor string
	if raw, err := os.ReadFile(s.mountinfo); err == nil {
		majorMinor, _ = mountDeviceMajorMinor(string(raw), s.dataDir)
	}
	raw, err := os.ReadFile(s.diskstats)
	if err != nil {
		return nil
	}
	ops, waitMs, ok := parseDiskstats(string(raw), majorMinor)
	if !ok {
		return nil
	}
	var latency *float64
	if s.hasPrev {
		if v, valid := diskLatencyDelta(s.prevOps, s.prevWait, ops, waitMs); valid {
			latency = &v
		}
	}
	s.prevOps = ops
	s.prevWait = waitMs
	s.hasPrev = true
	return latency
}

func diskLatencyDelta(prevOps, prevWait, ops, wait uint64) (float64, bool) {
	if ops < prevOps || wait < prevWait {
		return 0, false
	}
	if ops == prevOps {
		return 0, true
	}
	return math.Round(float64(wait-prevWait)/float64(ops-prevOps)*10) / 10, true
}

// parseIOPressure extracts Linux PSI io some avg10 percentage.
func parseIOPressure(raw string) (float64, bool) {
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != "some" {
			continue
		}
		if v, ok := parsePSIAvg10(fields[1:]); ok {
			return v, true
		}
	}
	return 0, false
}

func parsePSIAvg10(fields []string) (float64, bool) {
	for _, field := range fields {
		valStr, ok := strings.CutPrefix(field, "avg10=")
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		v = min(max(v, 0), 100)
		return math.Round(v*10) / 10, true
	}
	return 0, false
}

// mountDeviceMajorMinor returns the non-virtual major:minor backing target from /proc/self/mountinfo.
func mountDeviceMajorMinor(mountinfo, target string) (string, bool) {
	cleanTarget := path.Clean(target)
	bestLen := -1
	bestDev := ""
	for line := range strings.SplitSeq(mountinfo, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		dev := fields[2]
		if dev == "" || strings.HasPrefix(dev, "0:") {
			continue
		}
		mp := path.Clean(strings.ReplaceAll(fields[4], `\040`, " "))
		matched := mp == cleanTarget || mp == "/" || strings.HasPrefix(cleanTarget, mp+"/")
		if !matched || len(mp) <= bestLen {
			continue
		}
		bestLen = len(mp)
		bestDev = dev
	}
	return bestDev, bestDev != ""
}

// parseDiskstats reads completed IO operations and wait milliseconds for majorMinor, falling back to physical whole disks.
func parseDiskstats(raw, majorMinor string) (ops, waitMs uint64, ok bool) {
	var totalOps, totalWait uint64
	var anyBase bool
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 14 {
			continue
		}
		reads, errR := strconv.ParseUint(fields[3], 10, 64)
		readMs, errRM := strconv.ParseUint(fields[6], 10, 64)
		writes, errW := strconv.ParseUint(fields[7], 10, 64)
		writeMs, errWM := strconv.ParseUint(fields[10], 10, 64)
		if errR != nil || errRM != nil || errW != nil || errWM != nil {
			continue
		}
		devOps := reads + writes
		devWait := readMs + writeMs
		if majorMinor != "" && fields[0]+":"+fields[1] == majorMinor {
			return devOps, devWait, true
		}
		if isBaseDiskName(fields[2]) {
			totalOps += devOps
			totalWait += devWait
			anyBase = true
		}
	}
	return totalOps, totalWait, anyBase
}

func isBaseDiskName(name string) bool {
	if rest, ok := strings.CutPrefix(name, "nvme"); ok {
		ctrl, ns, ok := strings.Cut(rest, "n")
		return ok && allDigits(ctrl) && allDigits(ns)
	}
	if rest, ok := strings.CutPrefix(name, "mmcblk"); ok {
		return allDigits(rest)
	}
	if rest, ok := strings.CutPrefix(name, "md"); ok {
		return allDigits(rest)
	}
	for _, prefix := range []string{"xvd", "sd", "vd", "hd"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			return allLowerLetters(rest)
		}
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func allLowerLetters(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}
