package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"felis.lolicon.best/internal/nodecontrol"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	nodeIOName     = "felis-node-io"
	nodeIOPort     = 8095
	nodeIOSelector = "app.kubernetes.io/name=felis,app.kubernetes.io/component=node-io"
)

// diskCounters are a machine's cumulative completed IO operations and their wait time on its data disk, with its current IO stall pressure.
type diskCounters struct {
	Disk        bool     `json:"disk"`
	Ops         uint64   `json:"ops"`
	WaitMs      uint64   `json:"waitMs"`
	PressurePct *float64 `json:"pressurePct,omitempty"`
}

// readDiskCounters reads /proc, which a container shares with the whole machine; the kubelet bind-mounts /etc/hostname from the node's data disk.
func readDiskCounters() diskCounters {
	var c diskCounters
	if raw, err := os.ReadFile("/proc/pressure/io"); err == nil {
		if v, ok := parseIOPressure(string(raw)); ok {
			c.PressurePct = &v
		}
	}
	var majorMinor string
	if raw, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		majorMinor, _ = mountDeviceMajorMinor(string(raw), "/etc/hostname")
	}
	if raw, err := os.ReadFile("/proc/diskstats"); err == nil {
		c.Ops, c.WaitMs, c.Disk = parseDiskstats(string(raw), majorMinor)
	}
	return c
}

// cmdNodeIO serves this machine's disk counters to felis-api from the felis-node-io DaemonSet.
func cmdNodeIO(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("node-io", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("listen", ":"+strconv.Itoa(nodeIOPort), "listen address")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /io", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(readDiskCounters())
	})
	srv := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 8 << 10}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	fmt.Fprintln(stdout, "node-io listening", *addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, "node-io:", err)
		return 1
	}
	return 0
}

// clusterNodeIO reads every node's counters from its felis-node-io pod and turns two successive readings into IO latency.
type clusterNodeIO struct {
	cs     kubernetes.Interface
	ns     string
	client *http.Client
	mu     sync.Mutex
	prev   map[string]diskCounters
}

func newClusterNodeIO(cs kubernetes.Interface, ns string) *clusterNodeIO {
	return &clusterNodeIO{cs: cs, ns: ns, client: &http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *clusterNodeIO) sample(ctx context.Context) ([]nodecontrol.NodeIO, error) {
	pods, err := s.cs.CoreV1().Pods(s.ns).List(ctx, metav1.ListOptions{LabelSelector: nodeIOSelector})
	if err != nil {
		return nil, err
	}
	readings := make([]diskCounters, len(pods.Items))
	read := make([]bool, len(pods.Items))
	var wg sync.WaitGroup
	for i := range pods.Items {
		p := &pods.Items[i]
		owner := metav1.GetControllerOf(p)
		if owner == nil || owner.Kind != "DaemonSet" || owner.Name != nodeIOName || p.Spec.NodeName == "" || p.Status.PodIP == "" {
			continue
		}
		wg.Go(func() { readings[i], read[i] = s.fetch(ctx, p.Status.PodIP) })
	}
	wg.Wait()

	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]diskCounters, len(pods.Items))
	out := []nodecontrol.NodeIO{}
	for i := range pods.Items {
		if !read[i] {
			continue
		}
		node, cur := pods.Items[i].Spec.NodeName, readings[i]
		next[node] = cur
		sample := nodecontrol.NodeIO{Node: node, PressurePct: cur.PressurePct}
		if prev, ok := s.prev[node]; ok && prev.Disk && cur.Disk {
			if v, valid := diskLatencyDelta(prev.Ops, prev.WaitMs, cur.Ops, cur.WaitMs); valid {
				sample.LatencyMs = &v
			}
		}
		if sample.LatencyMs != nil || sample.PressurePct != nil {
			out = append(out, sample)
		}
	}
	s.prev = next
	return out, nil
}

func (s *clusterNodeIO) fetch(ctx context.Context, ip string) (diskCounters, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(ip, strconv.Itoa(nodeIOPort))+"/io", nil)
	if err != nil {
		return diskCounters{}, false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return diskCounters{}, false
	}
	defer resp.Body.Close()
	var c diskCounters
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&c) != nil {
		return diskCounters{}, false
	}
	if c.PressurePct != nil {
		v := min(max(*c.PressurePct, 0), 100)
		c.PressurePct = &v
	}
	return c, true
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
