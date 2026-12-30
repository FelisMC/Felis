package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/build"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// LogStreamer returns ErrNotFound without a container that has output and ErrConsoleUnavailable on open failure; the caller closes the stream.
type LogStreamer interface {
	StreamLogs(ctx context.Context, name string) (io.ReadCloser, error)
}

const maxLogLineBytes = 256 * 1024

const sseHeartbeat = ": keepalive\n\n"

// heartbeatInterval must stay below Cloudflare's approximately 100-second idle timeout.
const heartbeatInterval = 25 * time.Second

// writeTimeout bounds stalled clients, whose closed receive windows do not cancel r.Context().
const writeTimeout = 30 * time.Second

// Periodic authorization checks and a maximum lifetime bound access after revocation.
var (
	streamRecheckEvery = time.Minute
	streamMaxLifetime  = 30 * time.Minute
)

// streamGuard returns nil on store outages; streamMaxLifetime still bounds access.
type streamGuard func(ctx context.Context) error

const sseRevoked = "event: revoked\ndata: access to this stream was withdrawn\n\n"

const maxResumeAge = time.Hour

type logSinceKey struct{}

func withLogSince(ctx context.Context, since time.Time) context.Context {
	return context.WithValue(ctx, logSinceKey{}, since)
}

func logSinceFromContext(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(logSinceKey{}).(time.Time)
	return t, ok && !t.IsZero()
}

// logSinceFromRequest accepts Unix-nanosecond Last-Event-ID values within maxResumeAge and no later than now; otherwise it returns zero.
func logSinceFromRequest(r *http.Request, now time.Time) time.Time {
	n, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if err != nil {
		return time.Time{}
	}
	t := time.Unix(0, n)
	// Values below 1e12 are Unix seconds.
	if n < 1e12 {
		t = time.Unix(n, 0)
	}
	if t.After(now) || now.Sub(t) > maxResumeAge {
		return time.Time{}
	}
	return t
}

type logTailKey struct{}

// withLogTail asks for the last lines a log has now, without following it.
func withLogTail(ctx context.Context, lines int64) context.Context {
	return context.WithValue(ctx, logTailKey{}, lines)
}

// stampedLogLine splits off the kubelet timestamp; a line without one counts as written now.
func stampedLogLine(raw string, now time.Time) (time.Time, string) {
	if stamp, rest, ok := strings.Cut(raw, " "); ok {
		if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			return t, rest
		}
	}
	return now, raw
}

// logEvent drops lines at or before since and ids each event by its kubelet timestamp.
func logEvent(raw string, since, now time.Time) (string, bool) {
	ts, text := stampedLogLine(raw, now)
	if !since.IsZero() && !ts.After(since) {
		return "", false
	}
	// A carriage return ends an SSE line, so output could otherwise forge event fields.
	text = strings.ReplaceAll(text, "\r", "")
	return "id: " + strconv.FormatInt(ts.UnixNano(), 10) + "\ndata: " + text + "\n\n", true
}

func podLogOptions(ctx context.Context, container string, tail int64) *corev1.PodLogOptions {
	opts := &corev1.PodLogOptions{Container: container, Follow: true, Timestamps: true}
	if lines, ok := ctx.Value(logTailKey{}).(int64); ok {
		opts.Follow, opts.TailLines = false, &lines
		return opts
	}
	if since, ok := logSinceFromContext(ctx); ok {
		st := metav1.NewTime(since)
		opts.SinceTime = &st
		return opts
	}
	opts.TailLines = &tail
	return opts
}

func startLogLineReader(ctx context.Context, src io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		r := bufio.NewReaderSize(src, 64*1024)
		for {
			line, err := readLogLine(r)
			if err != nil && line == "" {
				return
			}
			select {
			case lines <- line:
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines
}

const logLineCut = " … [line cut]"

// readLogLine returns the next line without its line ending, keeping the first maxLogLineBytes of a longer one.
func readLogLine(r *bufio.Reader) (string, error) {
	var line []byte
	cut := false
	for {
		part, err := r.ReadSlice('\n')
		keep := min(len(part), maxLogLineBytes-len(line))
		line = append(line, part[:keep]...)
		cut = cut || keep < len(part)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		text := strings.TrimRight(string(line), "\r\n")
		if cut {
			text += logLineCut
		}
		return text, err
	}
}

// relayLogStream commits SSE headers; validate JSON error conditions before calling it.
func relayLogStream(w http.ResponseWriter, r *http.Request, src io.ReadCloser, since time.Time, still streamGuard, closing <-chan struct{}) {
	defer src.Close()

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, newError(http.StatusInternalServerError, "internal",
			"streaming is unsupported by this server"))
		return
	}
	// ResponseController exposes flush errors that http.Flusher discards.
	rc := http.NewResponseController(w)
	// Clear the deadline so it cannot carry into the next keep-alive request.
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // disable proxy buffering
	w.WriteHeader(http.StatusOK)
	// A stalled header flush is bounded by the per-principal stream cap, not a write deadline.
	flusher.Flush()

	// Only the relay loop writes the response; cancellation releases scanner sends when the loop exits.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	lines := startLogLineReader(ctx, src)
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	recheck := time.NewTicker(streamRecheckEvery)
	defer recheck.Stop()
	expire := time.NewTimer(streamMaxLifetime)
	defer expire.Stop()

	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return
			}
			event, keep := logEvent(line, since, time.Now())
			if keep && !writeChunk(rc, w, event) {
				return
			}
		case <-recheck.C:
			if still != nil && still(ctx) != nil {
				writeChunk(rc, w, sseRevoked)
				return
			}
		case <-expire.C:
			return
		case <-closing:
			return
		case <-ticker.C:
			if !writeChunk(rc, w, sseHeartbeat) {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// writeChunk sets a deadline for both writes and flushes; a stalled socket may never cancel the request context.
func writeChunk(rc *http.ResponseController, w io.Writer, chunk string) bool {
	// Writers without deadline support leave the write unbounded.
	_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := io.WriteString(w, chunk); err != nil {
		return false
	}
	return rc.Flush() == nil
}

// serverLogContainer must match the operator's containerName.
const serverLogContainer = "minecraft"

// installContainer must match the operator's install step.
const installContainer = "install-server"

// logContainer names the container whose output the console shows: the game, or the install step before it; empty when neither has any.
func logContainer(p *corev1.Pod) string {
	if p.Status.Phase == corev1.PodRunning {
		return serverLogContainer
	}
	if p.Status.Phase != corev1.PodPending {
		return ""
	}
	for _, c := range p.Status.InitContainerStatuses {
		started := c.State.Running != nil || c.State.Terminated != nil || c.LastTerminationState.Terminated != nil
		if c.Name == installContainer && started {
			return installContainer
		}
	}
	return ""
}

const (
	// serverLogTailLines matches the number of lines the panel's console keeps.
	serverLogTailLines = 2000
	buildLogTailLines  = 200
)

// K8sLogStreamer requires pods:list and pods/log:get; log streaming does not require RCON credentials.
type K8sLogStreamer struct {
	clientset kubernetes.Interface
	namespace string
	tailLines int64
}

func NewK8sLogStreamer(cs kubernetes.Interface, namespace string) *K8sLogStreamer {
	return &K8sLogStreamer{clientset: cs, namespace: namespace, tailLines: serverLogTailLines}
}

// StreamLogs maps pods without output to ErrNotFound and stream-open failures to ErrConsoleUnavailable.
func (k *K8sLogStreamer) StreamLogs(ctx context.Context, name string) (io.ReadCloser, error) {
	// The server name is validated upstream as a DNS-1123 label.
	pods, err := k.clientset.CoreV1().Pods(k.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: v1alpha1.LabelServer + "=" + name + "," + v1alpha1.LabelComponent + "=" + gamePodComponent,
	})
	if err != nil {
		return nil, streamUnavailable(ctx, "server "+name, err)
	}

	for i := range pods.Items {
		container := logContainer(&pods.Items[i])
		if container == "" {
			continue
		}
		stream, err := k.clientset.CoreV1().Pods(k.namespace).GetLogs(pods.Items[i].Name,
			podLogOptions(ctx, container, k.tailLines)).Stream(ctx)
		if err != nil {
			return nil, streamUnavailable(ctx, "server "+name, err)
		}
		return stream, nil
	}
	return nil, ErrNotFound
}

// streamUnavailable logs the cause, which the answer to the client leaves out.
func streamUnavailable(ctx context.Context, what string, err error) error {
	if ctx.Err() == nil {
		log.Printf("api: open the log of %s (request_id=%s): %v", what, requestIDFromContext(ctx), err)
	}
	return fmt.Errorf("%w: %w", ErrConsoleUnavailable, err)
}

// K8sBuildLogStreamer follows only the build container; an active init container may still have Pod phase Pending.
type K8sBuildLogStreamer struct {
	clientset kubernetes.Interface
	namespace string
	tailLines int64
}

// NewK8sBuildLogStreamer requires the same namespace used by Builder for its Jobs.
func NewK8sBuildLogStreamer(cs kubernetes.Interface, namespace string) *K8sBuildLogStreamer {
	return &K8sBuildLogStreamer{clientset: cs, namespace: namespace, tailLines: buildLogTailLines}
}

// StreamLogs maps missing build pods to ErrNotFound and stream-open failures to ErrConsoleUnavailable.
func (k *K8sBuildLogStreamer) StreamLogs(ctx context.Context, buildID string) (io.ReadCloser, error) {
	pods, err := k.clientset.CoreV1().Pods(k.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: build.LabelBuildID + "=" + buildID,
	})
	if err != nil {
		return nil, streamUnavailable(ctx, "build "+buildID, err)
	}
	if len(pods.Items) == 0 {
		return nil, ErrNotFound
	}
	// backoffLimit=0 and RestartPolicyNever limit each build Job to one Pod.
	pod := &pods.Items[0]

	stream, err := k.clientset.CoreV1().Pods(k.namespace).GetLogs(pod.Name,
		podLogOptions(ctx, buildLogContainer(pod), k.tailLines)).Stream(ctx)
	if err != nil {
		return nil, streamUnavailable(ctx, "build "+buildID, err)
	}
	return stream, nil
}

// buildLogContainer is the build step, or the step that failed before the build could start.
func buildLogContainer(pod *corev1.Pod) string {
	for _, st := range pod.Status.InitContainerStatuses {
		if st.Name == build.ContainerBuild {
			break
		}
		if t := st.State.Terminated; t != nil && t.ExitCode != 0 {
			return st.Name
		}
	}
	return build.ContainerBuild
}
