// Package build runs isolated build/scan Jobs; only the API records results and admits images in the database.
package build

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"felis.lolicon.best/internal/metrics"
	"felis.lolicon.best/internal/randid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type Status string

const (
	StatusPending   Status = "pending"
	StatusBuilding  Status = "building"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

func (s Status) terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

// JobPhase is the build Pod's lifecycle as observed from the K8s Job.
type JobPhase int

const (
	JobUnknown JobPhase = iota // Job not found (e.g. garbage-collected); treated as failed
	JobPending
	JobRunning
	JobSucceeded // scan gate passed and the image was pushed
	JobFailed    // the build, the scan gate or the push failed; nothing is admitted
)

// Values of image_whitelist.source.
const (
	SourceBuilt    = "built"
	SourceExternal = "external"
)

var ErrNotFound = errors.New("build: not found")

var ErrAlreadyTerminal = errors.New("build: already in a terminal state")

// ErrInvalid wraps request-validation failures; callers map it to 400.
var ErrInvalid = errors.New("build: invalid request")

type Request struct {
	ImageRef   string // push target; must be under the configured internal registry
	Dockerfile string
	ContextRef string // URL of an uploaded submission's tar.gz context on the internal API face
	// ContextDigest is the lowercase hex sha256 the fetch step enforces.
	ContextDigest string
	BaseImage     string // base image after FROM, audit only
	RequestedBy   string // username of the administrator, also added_by of the admitted image
}

type Build struct {
	ID          string     `json:"id"`
	ImageRef    string     `json:"image_ref"`
	Status      Status     `json:"status"`
	Dockerfile  string     `json:"dockerfile,omitempty"`
	ContextRef  string     `json:"context_ref,omitempty"`
	BaseImage   string     `json:"base_image,omitempty"`
	RequestedBy string     `json:"requested_by"`
	JobName     string     `json:"job_name,omitempty"`
	LogRef      string     `json:"log_ref,omitempty"`
	Error       string     `json:"error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`

	ContextDigest string `json:"context_digest,omitempty"` // Request.ContextDigest: the bytes the build was allowed to consume
}

type Image struct {
	ImageRef string    `json:"image_ref"`
	Source   string    `json:"source"`
	BuildID  string    `json:"build_id,omitempty"`
	AddedBy  string    `json:"added_by"`
	Enabled  bool      `json:"enabled"`
	AddedAt  time.Time `json:"added_at"`
}

// Query matches a build id or status exactly, or any part of the image ref, ignoring case; empty matches all.
type ListOpts struct {
	Query  string
	Limit  int
	Offset int
}

const (
	DefaultListLimit = 20
	MaxListLimit     = 100
)

// Store is the persistence the Builder depends on (image_builds and image_whitelist).
type Store interface {
	CreateBuild(ctx context.Context, b *Build) error
	// GetBuild returns ErrNotFound for an unknown id.
	GetBuild(ctx context.Context, id string) (*Build, error)
	// LatestBuilds returns the newest build of each context and image reference, without their Dockerfile.
	LatestBuilds(ctx context.Context, contextRefs []string) ([]Build, error)
	SetBuildJob(ctx context.Context, id, jobName string) error
	// FinishBuild records a failed or cancelled build and returns ErrAlreadyTerminal when another writer finished it first.
	FinishBuild(ctx context.Context, id string, status Status, errMsg string, at time.Time) error
	// AdmitBuild marks img.BuildID succeeded and upserts its enabled source=built whitelist row together; an already finished build admits nothing and returns ErrAlreadyTerminal.
	AdmitBuild(ctx context.Context, img Image) error
	// ListUnfinishedBuilds returns pending and building builds, oldest first.
	ListUnfinishedBuilds(ctx context.Context) ([]Build, error)
	// ListBuilds returns one page, newest first, and the total match count; rows omit the Dockerfile.
	ListBuilds(ctx context.Context, opts ListOpts) ([]Build, int, error)
	// SaveScan replaces any earlier scan record of the build.
	SaveScan(ctx context.Context, s Scan) error
	// GetScan returns ErrNotFound when the build has no scan.
	GetScan(ctx context.Context, buildID string) (*Scan, error)
	ListImages(ctx context.Context) ([]Image, error)
	// AddExternalImage upserts a source=external row with no build_id.
	AddExternalImage(ctx context.Context, img Image) error
	// RemoveImage returns ErrNotFound for an unknown ref.
	RemoveImage(ctx context.Context, imageRef string) error
}

type Jobs interface {
	CreateBuildJob(ctx context.Context, p JobParams) (jobName string, err error)
	JobPhase(ctx context.Context, jobName string) (JobPhase, error)
	// CancelBuildJob deletes the Job and its pods, tolerating not-found.
	CancelBuildJob(ctx context.Context, jobName string) error
}

// JobOutcomes reads what a build pod left behind; a nil JobOutcomes keeps Sync to the Job phase alone.
type JobOutcomes interface {
	Outcome(ctx context.Context, buildID string) (Outcome, error)
	// PushedBeforeStop waits until the pod of a deleted Job can no longer push and reports whether its image was published.
	PushedBeforeStop(ctx context.Context, buildID string) bool
	// Waiting says what keeps the pod of a running Job from starting, "" for nothing; ok is false when no live pod could be read.
	Waiting(ctx context.Context, buildID string) (reason string, ok bool)
}

type Outcome struct {
	Pushed           bool   // the image is in the registry, even while the Job still counts as running
	FailedStep       string // container whose non-zero exit ended the pod; "" when none did
	ExitCode         int32
	OutOfMemory      bool   // FailedStep went over its memory limit
	Message          string // termination message
	Stopped          string // why the node ended the pod, such as an eviction
	DeadlineExceeded bool   // the Job ran past activeDeadlineSeconds
	CompletedAt      *metav1.Time
	// Scan is nil when scan-gate never ran or its log held no envelope; ScanErr then says why.
	Scan    *ScanEnvelope
	ScanErr error
}

type Config struct {
	Namespace string // isolated build namespace
	// ServiceAccount is the weak SA the build Pod runs as; it must not be the felis-api SA.
	ServiceAccount string
	// RegistryURL is the internal registry builds push to; image refs must be under it.
	RegistryURL string
	// FelisImage runs every step of a build Pod except the build and the scan.
	FelisImage string
	// TrivyDBRepository overrides --db-repository; empty uses the platform registry's copy when RegistryURL is set.
	TrivyDBRepository string
	// TrivyJavaDBRepository overrides --java-db-repository and defaults like TrivyDBRepository.
	TrivyJavaDBRepository string
	// Tool images default to the platform registry's copies (Tools); builds without a user namespace use the rootless one.
	BuildKitImage         string
	BuildKitRootlessImage string
	TrivyImage            string
	// ScanFailOn lists blocking severities (empty applies DefaultScanFailOn); see ScanPolicy.
	ScanFailOn      []string
	ScanFailUnfixed bool
	ScanAccept      []string      // finding ids that never block
	Deadline        time.Duration // activeDeadlineSeconds
	// MaxDockerfileBytes caps the uploaded Dockerfile; zero applies the default.
	MaxDockerfileBytes int
	CPULimit           string // per build container
	MemLimit           string // per build container
	// DiskLimit caps ephemeral storage: extracted context, unpacked base image and image tarball together.
	DiskLimit string
	// UserNamespaces is UserNamespacesOn, UserNamespacesOff or UserNamespacesAuto (default, follows UserNamespacesProbe).
	UserNamespaces string
	// UserNamespacesProbe carries ProbeUserNamespaces' verdict to every copy of this Config; nil keeps "auto" off.
	UserNamespacesProbe *atomic.Pointer[bool]
	RuntimeClass        string

	// MaxConcurrent caps running build Jobs, up to MaxConcurrentLimit; excess builds stay pending until SyncAll starts them.
	MaxConcurrent int

	// Send context tokens only to ContextOrigin; an empty origin rejects all HTTP contexts.
	ContextOrigin      string
	NodeSelector       map[string]string
	Tolerations        []corev1.Toleration
	RegistryBuildToken string
}

const (
	UserNamespacesAuto = "auto"
	UserNamespacesOn   = "on"
	UserNamespacesOff  = "off"
)

// userNamespaces is undecided under "auto" until the startup probe answers; builds stay queued meanwhile.
func (c Config) userNamespaces() (enabled, decided bool) {
	switch c.UserNamespaces {
	case UserNamespacesOn:
		return true, true
	case UserNamespacesOff:
		return false, true
	case UserNamespacesAuto, "":
		if c.UserNamespacesProbe == nil {
			return false, true
		}
		verdict := c.UserNamespacesProbe.Load()
		if verdict == nil {
			return false, false
		}
		return *verdict, true
	default:
		return false, true
	}
}

const (
	defaultNamespace      = "felis-build"
	defaultServiceAccount = "felis-build"
	defaultDeadline       = 30 * time.Minute
	defaultMaxDockerfile  = 256 * 1024 // 256 KiB
	defaultCPULimit       = "2"
	defaultMemLimit       = "4Gi"
	defaultDiskLimit      = "12Gi"
	defaultMaxConcurrent  = 2
)

// MaxConcurrentLimit is the highest MaxConcurrent accepted; the chart's felis-build-quota fits this many build pods plus the user-namespace probe.
const MaxConcurrentLimit = 6

func (c Config) withDefaults() Config {
	if c.Namespace == "" {
		c.Namespace = defaultNamespace
	}
	if c.ServiceAccount == "" {
		c.ServiceAccount = defaultServiceAccount
	}
	if c.BuildKitImage == "" {
		c.BuildKitImage = toolRef(c.RegistryURL, "buildkit")
	}
	if c.BuildKitRootlessImage == "" {
		c.BuildKitRootlessImage = toolRef(c.RegistryURL, "buildkit-rootless")
	}
	if c.TrivyImage == "" {
		c.TrivyImage = toolRef(c.RegistryURL, "trivy")
	}
	if c.TrivyDBRepository == "" && c.RegistryURL != "" {
		c.TrivyDBRepository = toolRef(c.RegistryURL, "trivy-db")
	}
	if c.TrivyJavaDBRepository == "" && c.RegistryURL != "" {
		c.TrivyJavaDBRepository = toolRef(c.RegistryURL, "trivy-java-db")
	}
	if c.Deadline <= 0 {
		c.Deadline = defaultDeadline
	}
	if c.MaxDockerfileBytes <= 0 {
		c.MaxDockerfileBytes = defaultMaxDockerfile
	}
	if c.CPULimit == "" {
		c.CPULimit = defaultCPULimit
	}
	if c.MemLimit == "" {
		c.MemLimit = defaultMemLimit
	}
	if c.DiskLimit == "" {
		c.DiskLimit = defaultDiskLimit
	}
	if c.UserNamespaces == "" {
		c.UserNamespaces = UserNamespacesAuto
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = defaultMaxConcurrent
	}
	if c.MaxConcurrent > MaxConcurrentLimit {
		c.MaxConcurrent = MaxConcurrentLimit
	}
	if len(c.ScanFailOn) == 0 {
		c.ScanFailOn = DefaultScanFailOn
	}
	return c
}

// startMu serializes Job starts, settlements and cancellations, so two submissions cannot take the last free slot and no build starts or fails while it is being cancelled.
type Builder struct {
	Store  Store
	Jobs   Jobs
	Config Config
	// Outcomes reads a finished pod's failed step and scan envelope; nil records a generic failure and no scan.
	Outcomes JobOutcomes

	startMu sync.Mutex
	// waiting keeps what last kept each running build's pod from starting, since the deadline deletes the pod; guarded by startMu.
	waiting map[string]string

	Now func() time.Time // defaults to time.Now
}

func (b *Builder) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Submit returns a pending build when the concurrency limit is reached or its Job cannot be created right now.
func (b *Builder) Submit(ctx context.Context, req Request) (*Build, error) {
	cfg := b.Config.withDefaults()
	if err := Validate(req, cfg); err != nil {
		return nil, err
	}

	now := b.now()
	bld := &Build{
		ID:          "bld-" + randid.Hex(8),
		ImageRef:    req.ImageRef,
		Status:      StatusPending,
		Dockerfile:  req.Dockerfile,
		ContextRef:  req.ContextRef,
		BaseImage:   req.BaseImage,
		RequestedBy: req.RequestedBy,
		CreatedAt:   now,
	}
	bld.ContextDigest = req.ContextDigest
	if err := b.Store.CreateBuild(ctx, bld); err != nil {
		return nil, err
	}

	b.startMu.Lock()
	defer b.startMu.Unlock()
	_, decided := cfg.userNamespaces()
	running, err := b.running(ctx)
	if err != nil || !decided || running >= cfg.MaxConcurrent {
		return bld, nil // queued; SyncAll retries the start
	}
	started, err := b.start(ctx, bld, cfg)
	if err != nil && bld.Status == StatusPending {
		log.Printf("build: %s stays queued: %v", bld.ID, err)
		return bld, nil
	}
	return started, err
}

func (b *Builder) running(ctx context.Context) (int, error) {
	builds, err := b.Store.ListUnfinishedBuilds(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range builds {
		if builds[i].Status == StatusBuilding {
			n++
		}
	}
	return n, nil
}

// start requires the caller to hold startMu; the build stays pending when the cluster cannot answer right now.
func (b *Builder) start(ctx context.Context, bld *Build, cfg Config) (*Build, error) {
	jobName, err := b.Jobs.CreateBuildJob(ctx, buildJobParams(bld, cfg))
	if transientJobError(err) {
		return nil, fmt.Errorf("build: create job: %w", err)
	}
	if err != nil {
		_ = b.Store.FinishBuild(ctx, bld.ID, StatusFailed, "job creation failed: "+err.Error(), b.now())
		// Counted here because this path bypasses finish; the FinishBuild error is ignored.
		metrics.ImageBuildFailuresTotal.Inc()
		bld.Status = StatusFailed
		bld.Error = "job creation failed: " + err.Error()
		return bld, fmt.Errorf("build: create job: %w", err)
	}

	if err := b.Store.SetBuildJob(ctx, bld.ID, jobName); err != nil {
		return nil, errors.Join(err, b.Jobs.CancelBuildJob(context.WithoutCancel(ctx), jobName))
	}
	bld.JobName = jobName
	bld.Status = StatusBuilding
	return bld, nil
}

func transientJobError(err error) bool {
	if apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) || apierrors.IsServiceUnavailable(err) ||
		apierrors.IsTooManyRequests(err) || apierrors.IsInternalError(err) {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func buildJobParams(bld *Build, cfg Config) JobParams {
	userNamespaces, _ := cfg.userNamespaces()
	buildKitImage := cfg.BuildKitRootlessImage
	if userNamespaces {
		buildKitImage = cfg.BuildKitImage
	}
	return JobParams{
		BuildID:               bld.ID,
		ImageRef:              bld.ImageRef,
		ContextRef:            bld.ContextRef,
		ContextDigest:         bld.ContextDigest,
		Namespace:             cfg.Namespace,
		ServiceAccount:        cfg.ServiceAccount,
		RegistryURL:           cfg.RegistryURL,
		FelisImage:            cfg.FelisImage,
		TrivyDBRepository:     cfg.TrivyDBRepository,
		TrivyJavaDBRepository: cfg.TrivyJavaDBRepository,
		BuildKitImage:         buildKitImage,
		TrivyImage:            cfg.TrivyImage,
		ScanFailOn:            cfg.ScanFailOn,
		ScanFailUnfixed:       cfg.ScanFailUnfixed,
		ScanAccept:            cfg.ScanAccept,
		Deadline:              cfg.Deadline,
		CPULimit:              cfg.CPULimit,
		MemLimit:              cfg.MemLimit,
		DiskLimit:             cfg.DiskLimit,
		UserNamespaces:        userNamespaces,
		RuntimeClass:          cfg.RuntimeClass,
		NodeSelector:          cfg.NodeSelector,
		Tolerations:           cfg.Tolerations,
	}
}

func (b *Builder) Get(ctx context.Context, id string) (*Build, error) {
	return b.Store.GetBuild(ctx, id)
}

func (b *Builder) LatestBuilds(ctx context.Context, contextRefs []string) ([]Build, error) {
	return b.Store.LatestBuilds(ctx, contextRefs)
}

func (b *Builder) ListBuilds(ctx context.Context, opts ListOpts) ([]Build, int, error) {
	opts.Query = strings.TrimSpace(opts.Query)
	if opts.Limit <= 0 {
		opts.Limit = DefaultListLimit
	}
	opts.Limit = min(opts.Limit, MaxListLimit)
	opts.Offset = max(opts.Offset, 0)
	return b.Store.ListBuilds(ctx, opts)
}

// Sync settles a build whose Job has ended and returns the stored build when another caller settled it first.
func (b *Builder) Sync(ctx context.Context, id string) (*Build, error) {
	bld, err := b.Store.GetBuild(ctx, id)
	if err != nil || bld.Status.terminal() {
		return bld, err
	}
	b.startMu.Lock()
	defer b.startMu.Unlock()
	bld, err = b.settle(ctx, id)
	if errors.Is(err, ErrAlreadyTerminal) {
		return b.Store.GetBuild(ctx, id)
	}
	return bld, err
}

// settle requires the caller to hold startMu and stores scan results before it finishes a build; success admits the image and failures retain their reasons.
func (b *Builder) settle(ctx context.Context, id string) (*Build, error) {
	bld, err := b.Store.GetBuild(ctx, id)
	if err != nil {
		return nil, err
	}
	if bld.Status.terminal() {
		return bld, nil
	}
	if bld.JobName == "" {
		if bld.Status == StatusPending {
			return bld, nil // queued; SyncAll starts it
		}
		return b.finish(ctx, bld, StatusFailed, "no build job recorded")
	}

	phase, err := b.Jobs.JobPhase(ctx, bld.JobName)
	if err != nil {
		return nil, err
	}
	if phase != JobSucceeded && phase != JobFailed && phase != JobUnknown {
		b.noteWaiting(ctx, bld.ID)
		return bld, nil // JobPending / JobRunning
	}
	if phase == JobUnknown {
		return b.finish(ctx, bld, StatusFailed, "the build job is gone: it was deleted before it finished")
	}
	out, err := b.outcome(ctx, bld.ID)
	if err != nil {
		return nil, err
	}
	if phase == JobSucceeded && out.ScanErr != nil {
		if out.CompletedAt != nil && b.now().Sub(out.CompletedAt.Time) < scanReadWindow {
			return bld, nil
		}
		log.Printf("build: %s is published without its scan report: %v", bld.ID, out.ScanErr)
	}
	if err := b.saveScan(ctx, bld.ID, out.Scan); err != nil {
		return nil, err
	}
	if phase == JobSucceeded {
		return b.admit(ctx, bld)
	}
	return b.finish(ctx, bld, StatusFailed, b.failureReason(bld.ID, out))
}

// scanReadWindow is how long a completed build waits for a scan report that cannot be read.
const scanReadWindow = 5 * time.Minute

// noteWaiting requires the caller to hold startMu.
func (b *Builder) noteWaiting(ctx context.Context, id string) {
	if b.Outcomes == nil {
		return
	}
	reason, ok := b.Outcomes.Waiting(ctx, id)
	if !ok {
		return
	}
	if b.waiting == nil {
		b.waiting = map[string]string{}
	}
	b.waiting[id] = reason
}

func (b *Builder) outcome(ctx context.Context, id string) (Outcome, error) {
	if b.Outcomes == nil {
		return Outcome{}, nil
	}
	return b.Outcomes.Outcome(ctx, id)
}

func (b *Builder) saveScan(ctx context.Context, id string, env *ScanEnvelope) error {
	if env == nil {
		return nil
	}
	scan, err := newScan(id, env, b.now())
	if err != nil {
		return err
	}
	return b.Store.SaveScan(ctx, scan)
}

// admit finishes a build whose image is in the registry.
func (b *Builder) admit(ctx context.Context, bld *Build) (*Build, error) {
	now := b.now()
	if err := b.Store.AdmitBuild(ctx, Image{
		ImageRef: bld.ImageRef,
		Source:   SourceBuilt,
		BuildID:  bld.ID,
		AddedBy:  bld.RequestedBy,
		Enabled:  true,
		AddedAt:  now,
	}); err != nil {
		return nil, err
	}
	delete(b.waiting, bld.ID)
	bld.Status, bld.Error, bld.FinishedAt = StatusSucceeded, "", &now
	return bld, nil
}

var stepNames = map[string]string{
	ContainerGate:     "the egress gate",
	ContainerFetch:    "fetching the build context",
	ContainerBuild:    "the image build",
	ContainerTrivy:    "the vulnerability scan",
	ContainerSBOM:     "writing the SBOM",
	ContainerScanGate: "the scan gate",
	ContainerPush:     "the registry push",
}

const maxFailureMessage = 600 // bytes

func stepName(container string) string {
	return cmp.Or(stepNames[container], "the "+container+" step")
}

// failureReason is the error a failed build records: the scan verdict, the limit it ran into, or the failed step with its message tail.
func (b *Builder) failureReason(id string, out Outcome) string {
	cfg := b.Config.withDefaults()
	switch {
	case out.Scan != nil && out.Scan.Summary.Blocked:
		return out.Scan.Summary.Reason()
	case out.DeadlineExceeded:
		msg := fmt.Sprintf("the build ran past its %s deadline", cfg.Deadline)
		if waiting := messageTail(b.waiting[id]); waiting != "" {
			msg += "; " + waiting
		}
		return msg
	case out.Stopped != "":
		msg := "the node stopped the build pod: " + messageTail(out.Stopped)
		if strings.Contains(out.Stopped, cfg.DiskLimit) {
			msg += " (build_disk_limit = " + cfg.DiskLimit + ")"
		}
		return msg
	case out.OutOfMemory:
		return fmt.Sprintf("%s ran out of memory (build_mem_limit = %s)", stepName(out.FailedStep), cfg.MemLimit)
	case out.FailedStep == "":
		return "the build job failed"
	}
	msg := fmt.Sprintf("%s failed (exit %d)", stepName(out.FailedStep), out.ExitCode)
	if tail := messageTail(out.Message); tail != "" {
		msg += ": " + tail
	}
	if out.FailedStep == ContainerScanGate && out.ScanErr != nil {
		msg += "; the scan report could not be read back: " + out.ScanErr.Error()
	}
	return msg
}

// messageTail joins the last three lines of m that hold text on one line with control characters removed, capped at maxFailureMessage bytes.
func messageTail(m string) string {
	var lines []string
	for _, l := range strings.Split(m, "\n") {
		if l = strings.TrimSpace(Printable(strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", " "))); strings.Trim(l, "-") != "" {
			lines = append(lines, l)
		}
	}
	lines = lines[max(0, len(lines)-3):]
	out := strings.Join(lines, " | ")
	if len(out) > maxFailureMessage {
		out = "…" + strings.ToValidUTF8(out[len(out)-maxFailureMessage:], "")
	}
	return out
}

func (b *Builder) Scan(ctx context.Context, id string) (*Scan, error) {
	return b.Store.GetScan(ctx, id)
}

// SyncAll settles running builds, then starts queued builds oldest first; one failing build does not block the others.
func (b *Builder) SyncAll(ctx context.Context) (int, error) {
	builds, err := b.Store.ListUnfinishedBuilds(ctx)
	if err != nil {
		return 0, err
	}
	advanced := 0
	var errs []error
	for i := range builds {
		if builds[i].Status == StatusPending && builds[i].JobName == "" {
			continue // queued; startQueued below
		}
		bld, err := b.Sync(ctx, builds[i].ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("build %s: %w", builds[i].ID, err))
			continue
		}
		if bld.Status.terminal() {
			advanced++
		}
	}
	started, err := b.startQueued(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	advanced += started
	return advanced, errors.Join(errs...)
}

// startQueued starts pending builds oldest first and returns how many failed outright, which count as advanced.
func (b *Builder) startQueued(ctx context.Context) (int, error) {
	cfg := b.Config.withDefaults()
	if _, decided := cfg.userNamespaces(); !decided {
		return 0, nil
	}
	b.startMu.Lock()
	defer b.startMu.Unlock()
	builds, err := b.Store.ListUnfinishedBuilds(ctx)
	if err != nil {
		return 0, err
	}
	running := 0
	for i := range builds {
		if builds[i].Status == StatusBuilding {
			running++
		}
	}
	failed := 0
	var errs []error
	for i := range builds {
		if running >= cfg.MaxConcurrent {
			break
		}
		bld := &builds[i]
		if bld.Status != StatusPending || bld.JobName != "" {
			continue
		}
		if _, err := b.start(ctx, bld, cfg); err != nil {
			errs = append(errs, fmt.Errorf("build %s: %w", bld.ID, err))
			if bld.Status == StatusFailed {
				failed++
			}
			continue
		}
		running++
	}
	return failed, errors.Join(errs...)
}

// Cancel deletes the build's Job and marks it cancelled; a build that finished or published its image first returns ErrAlreadyTerminal.
func (b *Builder) Cancel(ctx context.Context, id string) (*Build, error) {
	b.startMu.Lock()
	defer b.startMu.Unlock()
	bld, err := b.Store.GetBuild(ctx, id)
	if err != nil {
		return nil, err
	}
	if bld.JobName != "" && !bld.Status.terminal() {
		// A Job that ended since the last sync may already have pushed its image.
		if bld, err = b.settle(ctx, id); err != nil {
			return nil, err
		}
	}
	if bld.Status.terminal() {
		return nil, ErrAlreadyTerminal
	}
	out, err := b.outcome(ctx, bld.ID)
	if err != nil {
		return nil, err
	}
	if !out.Pushed {
		// A deleted Job cannot be settled later, so a client that disconnects must not interrupt the rest.
		ctx = context.WithoutCancel(ctx)
		if out.Pushed, err = b.stop(ctx, bld); err != nil {
			return nil, err
		}
	}
	if !out.Pushed {
		return b.finish(ctx, bld, StatusCancelled, "cancelled by administrator")
	}
	if err := b.saveScan(ctx, bld.ID, out.Scan); err != nil {
		return nil, err
	}
	if _, err := b.admit(ctx, bld); err != nil {
		return nil, err
	}
	return nil, ErrAlreadyTerminal
}

// stop deletes the build's Job and reports whether its push had already succeeded.
func (b *Builder) stop(ctx context.Context, bld *Build) (pushed bool, err error) {
	// A queued build can have a Job whose creation was never confirmed.
	if err := b.Jobs.CancelBuildJob(ctx, cmp.Or(bld.JobName, BuildJobName(bld.ID))); err != nil {
		return false, err
	}
	return b.Outcomes != nil && b.Outcomes.PushedBeforeStop(ctx, bld.ID), nil
}

func (b *Builder) finish(ctx context.Context, bld *Build, status Status, msg string) (*Build, error) {
	at := b.now()
	if err := b.Store.FinishBuild(ctx, bld.ID, status, msg, at); err != nil {
		return nil, err
	}
	if status == StatusFailed {
		// Counted after the status is persisted; cancellations are not failures.
		metrics.ImageBuildFailuresTotal.Inc()
	}
	delete(b.waiting, bld.ID)
	bld.Status = status
	bld.Error = msg
	bld.FinishedAt = &at
	return bld, nil
}

func (b *Builder) ListImages(ctx context.Context) ([]Image, error) {
	return b.Store.ListImages(ctx)
}

// AddExternalImage admits an externally-pushed image, enabled immediately and recorded with added_by.
func (b *Builder) AddExternalImage(ctx context.Context, imageRef, addedBy string) (*Image, error) {
	if err := ValidateImageRef(imageRef); err != nil {
		return nil, err
	}
	img := Image{
		ImageRef: imageRef,
		Source:   SourceExternal,
		AddedBy:  addedBy,
		Enabled:  true,
		AddedAt:  b.now(),
	}
	if err := b.Store.AddExternalImage(ctx, img); err != nil {
		return nil, err
	}
	return &img, nil
}

// RemoveImage withdraws an image from the whitelist without deleting its registry blob.
func (b *Builder) RemoveImage(ctx context.Context, imageRef string) error {
	return b.Store.RemoveImage(ctx, imageRef)
}

// ImageAdmitted requires an enabled whitelist entry that matches the reference.
func (b *Builder) ImageAdmitted(ctx context.Context, imageRef string) (bool, error) {
	if strings.TrimSpace(imageRef) == "" {
		return false, nil
	}
	images, err := b.Store.ListImages(ctx)
	if err != nil {
		return false, err
	}
	for _, img := range images {
		if img.Enabled && imageMatches(imageRef, img.ImageRef) {
			return true, nil
		}
	}
	return false, nil
}
