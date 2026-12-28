// Package nodecontrol describes the node and platform operations the panel starts and the task records they leave.
package nodecontrol

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
)

type TaskState string

const (
	TaskStateRunning   TaskState = "running"
	TaskStateSucceeded TaskState = "succeeded"
	TaskStateFailed    TaskState = "failed"
)

var ErrBusy = errors.New("a node operation is already running")
var ErrNotFound = errors.New("node operation not found")
var ErrNoOffsiteKey = errors.New("no off-site key is kept")
var namePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var targetPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.@:-]{0,252}$`)

func validNodeName(name string) bool {
	if len(name) > 63 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !namePattern.MatchString(label) {
			return false
		}
	}
	return true
}

type Request struct {
	Action             Action            `json:"action"`
	Name               string            `json:"name,omitempty"`
	SSHTarget          string            `json:"sshTarget,omitempty"`
	ExternalIP         string            `json:"externalIP,omitempty"`
	Peers              []string          `json:"peers,omitempty"`
	ConfirmMaintenance bool              `json:"confirmMaintenance"`
	Params             map[string]string `json:"params,omitempty"`
	// Secrets are never persisted or reported; retries must supply them again.
	Secrets map[string]string `json:"secrets,omitempty"`
}

type Task struct {
	ID      string  `json:"id"`
	Request Request `json:"request"`
	// SecretNames lists the credentials the request came with, whose values are not kept.
	SecretNames []string        `json:"secretNames,omitempty"`
	Actor       string          `json:"actor"`
	State       TaskState       `json:"state"`
	Stage       string          `json:"stage"`
	StartedAt   time.Time       `json:"startedAt"`
	FinishedAt  *time.Time      `json:"finishedAt,omitempty"`
	Error       string          `json:"error,omitempty"`
	ErrorCode   FailureCode     `json:"errorCode,omitempty"`
	Outcome     TaskOutcome     `json:"outcome,omitempty"`
	Log         string          `json:"log,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	Artifact    string          `json:"artifact,omitempty"`
}

// FailureCode names a common cause of a failed task, which the panel explains in the reader's language.
type FailureCode string

const (
	FailureTunnelNotConnected FailureCode = "tunnel_not_connected"
	FailureBucketMissing      FailureCode = "bucket_missing"
	FailureBucketDenied       FailureCode = "bucket_denied"
	FailureBucketUnreachable  FailureCode = "bucket_unreachable"
	FailureBucketKeyMismatch  FailureCode = "bucket_key_mismatch"
	FailureUploadsWaiting     FailureCode = "uploads_waiting"
	FailureBuildsRunning      FailureCode = "builds_running"
	FailureWorldsIncomplete   FailureCode = "worlds_incomplete"
	FailureJobFailed          FailureCode = "job_failed"
)

// Failure is a task error with a known cause.
type Failure struct {
	Code FailureCode
	Err  error
}

func (f Failure) Error() string { return f.Err.Error() }

func (f Failure) Unwrap() error { return f.Err }

// TaskOutcome says what a failed task left behind when that differs from the previous settings.
type TaskOutcome string

const (
	OutcomeSaved   TaskOutcome = "saved"
	OutcomeUnknown TaskOutcome = "unknown"
)

const MaxResult = 256 << 10

type outcomeKey struct{}

type taskKey struct{}

// TaskInfo names the running task to its executor.
type TaskInfo struct {
	ID string
}

func WithTask(ctx context.Context, info TaskInfo) context.Context {
	return context.WithValue(ctx, taskKey{}, info)
}

func CurrentTask(ctx context.Context) (TaskInfo, bool) {
	info, ok := ctx.Value(taskKey{}).(TaskInfo)
	return info, ok
}

type outcome struct {
	mu       sync.Mutex
	result   json.RawMessage
	artifact string
}

func SetResult(ctx context.Context, v any) error {
	o, ok := ctx.Value(outcomeKey{}).(*outcome)
	if !ok {
		return errors.New("no host task is running")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > MaxResult {
		return errors.New("the task result is too large")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.result = raw
	return nil
}

// WithOutcome lets the executor's caller collect what SetResult and SetArtifact record.
func WithOutcome(ctx context.Context) (context.Context, func() (json.RawMessage, string)) {
	o := &outcome{}
	return context.WithValue(ctx, outcomeKey{}, o), func() (json.RawMessage, string) {
		o.mu.Lock()
		defer o.mu.Unlock()
		return o.result, o.artifact
	}
}

func SetArtifact(ctx context.Context, path string) error {
	o, ok := ctx.Value(outcomeKey{}).(*outcome)
	if !ok {
		return errors.New("no host task is running")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.artifact = path
	return nil
}

// NodeMemory is what a schedulable node can still promise: allocatable less pod requests and a reserve for maintenance Jobs.
type NodeMemory struct {
	Node  string `json:"node"`
	Bytes int64  `json:"bytes"`
	// Capacity is the node's total memory.
	Capacity int64 `json:"capacity,omitempty"`
}

// NodeIO is a node's block-device average IO latency and kernel IO stall pressure.
type NodeIO struct {
	Node        string   `json:"node"`
	LatencyMs   *float64 `json:"latencyMs,omitempty"`
	PressurePct *float64 `json:"pressurePct,omitempty"`
}

// ValidAlertKey accepts the printable keys the watchdog gives its findings.
func ValidAlertKey(key string) bool {
	if key == "" || len(key) > 200 {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
