// Package reaper archives and records worlds before deleting their PVCs, preserving backup access independently of server ownership.
package reaper

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/metrics"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/randid"
)

const Day = 24 * time.Hour

const (
	// absence between two runs means the host was off or its clock changed.
	absence     = 2 * Day
	absenceHold = Day
)

const ReasonInactive = "inactive_15d"

const ReasonReleased = "released"

const (
	ActionReapWorld    = "reap_world"
	ActionEvictBackup  = "evict_backup_early"
	ActionReleaseWorld = "release_world"
	ActionDeleteServer = "delete_server"
	ActionDiscardWorld = "discard_world"
	ActionRemoveCopy   = "remove_old_copy"
)

// oldCopyAge is how long the volume a migration left behind stays next to the new one.
const oldCopyAge = 7 * Day

// ErrNotFound skips worlds whose missing CRD prevents checking system-server exemptions.
var ErrNotFound = errors.New("reaper: server not found")

// ErrNotQuiet preserves the world for a later run while shutdown or another volume operation is in progress.
var ErrNotQuiet = errors.New("reaper: world not quiet")

var errStoreFull = errors.New("reaper: backup store full, world preserved")

var errRetention = errors.New("reaper: the archive retention is not longer than zero; nothing is removed")

// Tier names follow warning columns, not fixed durations; offsets come from Config.WarnBefore.
type Tier int

const (
	Tier3d Tier = iota
	Tier1d
)

// MaxWarnings is the number of tiers, and so the most entries of Config.WarnBefore that are sent.
const MaxWarnings = 2

type Config struct {
	IdleBeforeReap  time.Duration
	KeepIdle        bool            // team mode: only release and delete requests remove a world
	WarnBefore      []time.Duration // warning offsets before the deadline
	Retention       time.Duration   // archive retention after world deletion
	MaxLocalBytes   int64           // backup-store soft cap; zero is unlimited
	ManualRetention time.Duration
	ManualKeep      int
	ManualCooldown  time.Duration
	// ScheduledEvery=0 disables scheduled points; their keep and retention limits are separate from manual backups.
	ScheduledEvery time.Duration
	ScheduledKeep  int
	// TaskKeep counts the backups made by scheduled tasks; ScheduledRetention covers them too.
	TaskKeep           int
	ScheduledRetention time.Duration
	// RequireOffsite delays PVC deletion until the archive's offsite copy is recorded.
	RequireOffsite bool
	// VerifyEvery and VerifyPerRun bound full read-back checks, oldest unchecked archives first.
	VerifyEvery  time.Duration
	VerifyPerRun int
	PartialAfter time.Duration
}

func DefaultConfig() Config {
	return Config{
		IdleBeforeReap: 15 * Day,
		WarnBefore:     []time.Duration{3 * Day, 1 * Day},
		Retention:      90 * Day,
		MaxLocalBytes:  0,

		ManualRetention: 30 * Day,
		ManualKeep:      5,
		ManualCooldown:  10 * time.Minute,

		ScheduledEvery:     Day,
		ScheduledKeep:      7,
		TaskKeep:           7,
		ScheduledRetention: 90 * Day,

		VerifyEvery:  7 * Day,
		VerifyPerRun: 10,
		PartialAfter: 6 * time.Hour,
	}
}

// Notice is how long the removal of an idle world is announced before it may happen.
func (c Config) Notice() time.Duration {
	return max(Day, slices.Max(append([]time.Duration{0}, c.WarnBefore...)))
}

// RemovalAt is when an idle world may be removed: the idle period must have passed, and the notice period since noticeAt.
func (c Config) RemovalAt(lastActive, noticeAt time.Time) time.Time {
	idle, noticed := lastActive.Add(c.IdleBeforeReap), noticeAt.Add(c.Notice())
	if noticed.After(idle) {
		return noticed
	}
	return idle
}

// Candidate activity advances on real joins, not stops or wakes; newly created servers use creation time.
type Candidate struct {
	Name         string
	OwnerID      string // empty when unowned; still reaped but not warned
	Protected    bool   // never reaped for inactivity
	LastActiveAt time.Time
	Warned3dAt   time.Time // zero = not yet sent
	Warned1dAt   time.Time // zero = not yet sent
	IdleNoticeAt time.Time // zero = no removal announced
	// RetireRequestedAt zero means no request; pending release or deletion bypasses the idle deadline.
	RetireRequestedAt time.Time
	RetireDelete      bool
	// RemovalStarted means an earlier run archived the world and began to delete it.
	RemovalStarted bool
}

func (c Candidate) warnedAt(t Tier) time.Time {
	if t == Tier1d {
		return c.Warned1dAt
	}
	return c.Warned3dAt
}

func (c Candidate) retiring() bool { return !c.RetireRequestedAt.IsZero() }

func (c Candidate) lossConfirmed(crd ServerCRD) bool {
	return c.retiring() && c.RetireDelete && crd.WorldLost == v1alpha1.WorldLostValue(c.RetireRequestedAt)
}

type ServerCRD struct {
	Exempt  bool
	Program bool // nobody joins a program, so nothing tells that it is idle
	PVC     string
	UID     string
	// Revision changes with every start, because a start changes the server's spec.
	Revision string
	// Moved reports a world on a volume that a migration or failover created.
	Moved    bool
	Software *Software
	// WorldLost is the v1alpha1.WorldLostValue of the deletion request a platform Owner confirmed, or empty.
	WorldLost string
}

// Software is the server software a world ran on when it was archived.
type Software struct {
	Type             string `json:"type"`
	MinecraftVersion string `json:"minecraftVersion,omitempty"`
	Build            string `json:"build,omitempty"`
}

// SoftwareOf is nil for a server that runs a complete server image.
func SoftwareOf(s *v1alpha1.SoftwareSpec) *Software {
	if s == nil {
		return nil
	}
	return &Software{Type: s.Type, MinecraftVersion: s.MinecraftVersion, Build: s.Build}
}

// BackupRecord.FormerOwner is retained without a foreign key so backups can outlive server rows.
type BackupRecord struct {
	ID          string
	ServerName  string
	FormerOwner string
	BackupRef   string
	SizeBytes   int64
	Reason      string
	TakenAt     time.Time // zero = when the row is written
	ExpiresAt   time.Time
	// SHA256 is empty when the backend keeps no digest; SkippedEntries counts unsupported source entries.
	SHA256         string
	SkippedEntries int
	Software       *Software
	// WorldMark names the state of the world a reaper archive holds; an archive without one is never reused.
	WorldMark string
}

type Fresh struct {
	ID      string
	Ref     string
	SHA256  string
	Offsite bool
}

type StoredBackup struct {
	ID         string
	ServerName string
	BackupRef  string
	SizeBytes  int64
	Reason     string
	SHA256     string // "" when none was recorded
}

// AuditRecord stores FormerOwner in payload because audit_logs has no dedicated former-owner column.
type AuditRecord struct {
	Action      string
	ServerName  string
	FormerOwner string
}

type Store interface {
	// BeginRun records the run, withdraws every idle notice after an absence, and returns the time backups expire against, earlier than now while removals are on hold.
	BeginRun(ctx context.Context, now time.Time, clockUnsynced bool) (expireAsOf time.Time, err error)

	ListActiveServers(ctx context.Context) ([]Candidate, error)
	ActiveServer(ctx context.Context, name string) (c Candidate, ok bool, err error)

	// StartRemoval marks the server so its request can no longer be cancelled, or returns ErrNotQuiet when it changed since c was read.
	StartRemoval(ctx context.Context, c Candidate) error

	// WorldMark changes with the server's owner, claim, activity, restore, request and recorded world changes.
	WorldMark(ctx context.Context, server string) (string, error)

	// FreshBackup selects an intact reaper archive written for the same mark, preferring offsite copies so retries reuse existing backups.
	FreshBackup(ctx context.Context, server, mark string) (b Fresh, ok bool, err error)

	// BackupSince reports an intact backup of the server taken between since and now.
	BackupSince(ctx context.Context, server string, since time.Time) (bool, error)

	InsertBackup(ctx context.Context, rec BackupRecord) error

	// ReleaseWorld clears ownership, warnings, tags and wake grants while preserving the server row and pending deletion.
	ReleaseWorld(ctx context.Context, name string, at time.Time, clearPorts func(string) error) error

	// DeleteServerRow soft-deletes only a server with a pending request and returns ErrNotQuiet when there is none.
	DeleteServerRow(ctx context.Context, name string, at time.Time) error

	// DropUnmade soft-deletes the unused row that a creation cut short left behind during the last day.
	DropUnmade(ctx context.Context, name string, at time.Time) (bool, error)

	// RestartClock clears warnings on servers with no world to avoid retrying them as idle every run.
	RestartClock(ctx context.Context, name string, at time.Time) error

	MarkWarned(ctx context.Context, name string, tier Tier, at time.Time) error

	// SetIdleNotice announces the removal of an idle world, or withdraws the announcement when at is zero.
	SetIdleNotice(ctx context.Context, name string, at time.Time) error

	PresentBackupBytes(ctx context.Context) (int64, error)

	// EvictableBackups never lists reaper archives, which stay until they expire.
	EvictableBackups(ctx context.Context) ([]StoredBackup, error)

	// ListExpiredBackups includes present backups past retention and rows explicitly expired by their owner.
	ListExpiredBackups(ctx context.Context, now time.Time) ([]StoredBackup, error)

	// DeleteBackup runs remove and records the deletion; false means the backup was held or deleted since it was listed.
	DeleteBackup(ctx context.Context, id string, at time.Time, remove func() error) (bool, error)

	// BackupsToVerify orders never-checked archives first, then oldest verification times.
	BackupsToVerify(ctx context.Context, checkedBefore time.Time, limit int) ([]StoredBackup, error)
	// MarkBackupVerified also records the digest when older archives have none.
	MarkBackupVerified(ctx context.Context, id, sha256 string, at time.Time) error
	// MarkBackupCorrupt prevents reuse and restoration after read-back failure.
	MarkBackupCorrupt(ctx context.Context, id string, at time.Time) error
	LiveBackupRefs(ctx context.Context) ([]string, error)

	Audit(ctx context.Context, rec AuditRecord) error
}

type Cluster interface {
	Inspect(ctx context.Context, name string) (ServerCRD, error)
	// HoldWorld returns a context cancelled when the renewable lock is lost; never archive or delete after cancellation.
	HoldWorld(ctx context.Context, name string) (held context.Context, release func(), err error)
	WorldExists(ctx context.Context, pvc string) (bool, error)
	// WorldVolumes lists every volume of the server, including those it no longer uses.
	WorldVolumes(ctx context.Context, server string) ([]string, error)
	// OldCopies lists the volumes the server's current one replaced more than age ago, and when the server first ran on the current one.
	OldCopies(ctx context.Context, server string, age time.Duration) (volumes []string, ranSince time.Time, err error)
	DeletePVC(ctx context.Context, pvc string) error
	// DeleteServer requires the inspected UID and treats absence as success, leaving a same-name replacement untouched.
	DeleteServer(ctx context.Context, name, uid string) error
	ClearOwnerSettings(ctx context.Context, name, uid string) error
}

// Warner failures never block reaping; stamp warning delivery only after a successful send so later runs can retry.
type Warner interface {
	Warn(ctx context.Context, ownerID, server string, remaining time.Duration) error
}

// Reaper defaults Log to slog.Default and permits nil Warner and ClockUnsynced.
type Reaper struct {
	Cfg      Config
	Store    Store
	Cluster  Cluster
	Archiver backup.WorldArchiver
	Warner   Warner
	Log      *slog.Logger
	Now      func() time.Time
	// ClockUnsynced reports a host clock that NTP has not set.
	ClockUnsynced func() bool
	// Locate returns placement.ErrNodeLost for a world that cannot be read now; nil when every world is on this machine.
	Locate func(ctx context.Context, server string) error
	IDGen  func() string
}

type Summary struct {
	Evaluated      int
	WorldsReaped   int
	Released       int
	ServersDeleted int
	CopiesRemoved  int
	Warned         int
	// Skipped counts failures requiring retry, excluding exempt and missing-CRD servers unless an unguarded leftover world prevents deletion.
	Skipped         int
	StoreFull       int
	EvictedEarly    int
	BackupsExpired  int
	ExpireFailed    int
	AwaitingOffsite int
	AwaitingStop    int
	AwaitingNode    int
	Verified        int
	Corrupt         int
	VerifyFailed    int
	Swept           int
	OrphanArchives  int
	SweepFailed     bool
}

func (s Summary) Failed() bool {
	return s.Skipped > 0 || s.ExpireFailed > 0 || s.Corrupt > 0 || s.VerifyFailed > 0 || s.SweepFailed
}

func (r *Reaper) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Reaper) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Reaper) id() string {
	if r.IDGen != nil {
		return r.IDGen()
	}
	return "bk-" + randid.Hex(16)
}

func (r *Reaper) RunOnce(ctx context.Context) (Summary, error) {
	var sum Summary

	now := r.now()
	expireAsOf, err := r.beginRun(ctx, now)
	if err != nil {
		return sum, err
	}
	onHold := expireAsOf.Before(now)
	cands, err := r.Store.ListActiveServers(ctx)
	if err != nil {
		return sum, fmt.Errorf("reaper: list active servers: %w", err)
	}

	// Sort offsets largest-first so earlier warnings precede later warning tiers.
	offs := append([]time.Duration(nil), r.Cfg.WarnBefore...)
	sort.Slice(offs, func(i, j int) bool { return offs[i] > offs[j] })

	for _, c := range cands {
		sum.Evaluated++
		if err := r.evaluateCurrent(ctx, now, onHold, offs, c.Name, &sum); err != nil {
			if errors.Is(err, ErrNotQuiet) {
				sum.AwaitingStop++
				r.log().Warn("reaper: idle world not quiet, retrying next run", "server", c.Name, "why", err)
				continue
			}
			r.log().Error("reaper: skipping server", "server", c.Name, "err", err)
			sum.Skipped++
			if errors.Is(err, errStoreFull) {
				sum.StoreFull++
			}
		}
	}

	r.retain(ctx, now, expireAsOf, &sum)
	return sum, nil
}

func (r *Reaper) beginRun(ctx context.Context, now time.Time) (time.Time, error) {
	if r.Cfg.Retention <= 0 {
		return time.Time{}, errRetention
	}
	expireAsOf, err := r.Store.BeginRun(ctx, now, r.ClockUnsynced != nil && r.ClockUnsynced())
	if err != nil {
		return time.Time{}, fmt.Errorf("reaper: record the run: %w", err)
	}
	if expireAsOf.Before(now) {
		r.log().Warn("reaper: runs stopped for more than two days or the clock changed; for one day, and longer while the clock is not synchronized, "+
			"no idle world is removed and backups expire as of the last run before that", "last_run", expireAsOf)
	}
	return expireAsOf, nil
}

// RunRetention expires, verifies and sweeps archives without requiring a Cluster or touching worlds.
func (r *Reaper) RunRetention(ctx context.Context) (Summary, error) {
	var sum Summary
	now := r.now()
	expireAsOf, err := r.beginRun(ctx, now)
	if err != nil {
		return sum, err
	}
	r.retain(ctx, now, expireAsOf, &sum)
	return sum, nil
}

func (r *Reaper) retain(ctx context.Context, now, expireAsOf time.Time, sum *Summary) {
	r.expireBackups(ctx, now, expireAsOf, sum)
	r.verifyBackups(ctx, now, sum)
	r.sweepArchives(ctx, expireAsOf, sum)
}

// evaluateCurrent reads the server again before it evaluates it.
func (r *Reaper) evaluateCurrent(ctx context.Context, now time.Time, onHold bool, offs []time.Duration, name string, sum *Summary) error {
	c, ok, err := r.Store.ActiveServer(ctx, name)
	if err != nil {
		return fmt.Errorf("read the server again: %w", err)
	}
	if !ok {
		return nil
	}
	return r.evaluate(ctx, now, onHold, offs, c, sum)
}

// evaluate leaves idle worlds alone while onHold; a requested release or deletion and the end of an interrupted removal go ahead.
func (r *Reaper) evaluate(ctx context.Context, now time.Time, onHold bool, offs []time.Duration, c Candidate, sum *Summary) error {
	crd, err := r.Cluster.Inspect(ctx, c.Name)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return r.forgetServer(ctx, now, c, sum)
		}
		return fmt.Errorf("inspect: %w", err)
	}
	if crd.Exempt {
		if c.retiring() {
			r.log().Warn("reaper: a system server is never given up or deleted; request ignored", "server", c.Name)
		}
		return nil
	}
	if c.retiring() {
		return r.reap(ctx, now, c, sum)
	}
	if c.RemovalStarted {
		if done, err := r.settleRemoval(ctx, now, c, crd, sum); done || err != nil {
			return err
		}
	}
	if onHold {
		return nil
	}
	if crd.Moved {
		if err := r.removeOldCopies(ctx, c, sum); err != nil {
			return err
		}
	}
	announce := !r.Cfg.KeepIdle && !c.Protected && !crd.Program && now.Sub(c.LastActiveAt) > r.Cfg.IdleBeforeReap-r.Cfg.Notice()
	switch {
	case !announce && c.IdleNoticeAt.IsZero():
		return nil
	case !announce:
		return r.setIdleNotice(ctx, c.Name, time.Time{})
	case c.IdleNoticeAt.IsZero() || c.IdleNoticeAt.After(now):
		return r.setIdleNotice(ctx, c.Name, now)
	}
	removal := r.Cfg.RemovalAt(c.LastActiveAt, c.IdleNoticeAt)
	if now.After(removal) {
		return r.reap(ctx, now, c, sum)
	}
	r.maybeWarn(ctx, now, removal.Sub(now), offs, c, sum)
	return nil
}

// settleRemoval finishes an interrupted idle removal whose volume is gone, and withdraws one whose volume is left without an announcement.
func (r *Reaper) settleRemoval(ctx context.Context, now time.Time, c Candidate, crd ServerCRD, sum *Summary) (done bool, err error) {
	exists, err := r.Cluster.WorldExists(ctx, crd.PVC)
	switch {
	case err != nil:
		return true, fmt.Errorf("look up world volume: %w", err)
	case !exists:
		return true, r.reap(ctx, now, c, sum)
	case c.IdleNoticeAt.IsZero():
		return false, r.setIdleNotice(ctx, c.Name, time.Time{})
	}
	return false, nil
}

func (r *Reaper) setIdleNotice(ctx context.Context, server string, at time.Time) error {
	if err := r.Store.SetIdleNotice(ctx, server, at); err != nil {
		return fmt.Errorf("record idle notice: %w", err)
	}
	return nil
}

// removeOldCopies deletes the volumes earlier migrations left behind once an intact backup holds the world as the server ran it on its current volume.
func (r *Reaper) removeOldCopies(ctx context.Context, c Candidate, sum *Summary) error {
	volumes, ranSince, err := r.Cluster.OldCopies(ctx, c.Name, oldCopyAge)
	if err != nil {
		return fmt.Errorf("list old copies of the world: %w", err)
	}
	if len(volumes) == 0 {
		return nil
	}
	saved, err := r.Store.BackupSince(ctx, c.Name, ranSince)
	if err != nil {
		return fmt.Errorf("look up a newer backup: %w", err)
	}
	if !saved {
		return nil
	}
	for _, volume := range volumes {
		if err := r.Cluster.DeletePVC(ctx, volume); err != nil {
			return fmt.Errorf("delete old copy %s: %w", volume, err)
		}
		sum.CopiesRemoved++
		r.log().Info("reaper: old copy of a moved world removed", "server", c.Name, "volume", volume)
		if err := r.Store.Audit(ctx, AuditRecord{Action: ActionRemoveCopy, ServerName: c.Name}); err != nil {
			r.log().Error("reaper: audit remove_old_copy failed", "server", c.Name, "err", err)
		}
	}
	return nil
}

// worldMark names the state of a held world without using a clock, so an archive matches it only until the world changes.
func (r *Reaper) worldMark(ctx context.Context, server string, crd ServerCRD) (string, error) {
	recorded, err := r.Store.WorldMark(ctx, server)
	if err != nil {
		return "", fmt.Errorf("read the state of the world: %w", err)
	}
	return crd.Revision + " " + recorded, nil
}

func (r *Reaper) ensureWorldArchive(ctx context.Context, now time.Time, c Candidate, crd ServerCRD, sum *Summary) (string, bool, error) {
	mark, err := r.worldMark(ctx, c.Name, crd)
	if err != nil {
		return "", false, err
	}
	// Reuse an intact archive of the current world after partial failures instead of creating duplicates.
	fresh, ok, err := r.Store.FreshBackup(ctx, c.Name, mark)
	if err != nil {
		return "", false, fmt.Errorf("lookup fresh backup: %w", err)
	}
	if ok && r.Cfg.RequireOffsite && !fresh.Offsite {
		return fresh.Ref, false, nil
	}
	if ok {
		// Read back a reused archive before it becomes the only copy; corrupt archives are replaced while the world still exists.
		good, err := r.verifyOne(ctx, now, fresh.ID, fresh.Ref, fresh.SHA256, sum)
		if err != nil {
			return "", false, fmt.Errorf("read back archive %s: %w", fresh.ID, err)
		}
		if good {
			return fresh.Ref, fresh.Offsite, nil
		}
	}
	if err := r.makeRoom(ctx, now, c, crd, sum); err != nil {
		return "", false, err
	}
	a, err := r.Archiver.Archive(ctx, c.Name, crd.PVC)
	if err != nil {
		return "", false, fmt.Errorf("archive: %w", err)
	}
	skipped := max(len(a.Skipped), a.SkippedCount)
	if skipped > 0 {
		r.log().Warn("reaper: archive leaves out entries that are not plain files or directories",
			"server", c.Name, "count", skipped, "first", a.Skipped[:min(len(a.Skipped), 5)])
	}
	reason := ReasonInactive
	if c.retiring() {
		reason = ReasonReleased
	}
	rec := BackupRecord{
		ID: r.id(), ServerName: c.Name, FormerOwner: c.OwnerID,
		BackupRef: string(a.Ref), SizeBytes: a.Size, Reason: reason,
		ExpiresAt: now.Add(r.Cfg.Retention), SHA256: a.SHA256, SkippedEntries: skipped, Software: crd.Software, WorldMark: mark,
	}
	if err := r.Store.InsertBackup(ctx, rec); err != nil {
		if derr := r.Archiver.Delete(ctx, a.Ref); derr != nil {
			r.log().Error("reaper: orphan archive cleanup failed", "server", c.Name, "ref", a.Ref, "err", derr)
		}
		return "", false, fmt.Errorf("insert backup: %w", err)
	}
	return string(a.Ref), false, nil
}

// makeRoom evicts backups only for an archive that can be written now, so a world on a lost node costs nobody a backup.
func (r *Reaper) makeRoom(ctx context.Context, now time.Time, c Candidate, crd ServerCRD, sum *Summary) error {
	if r.Cfg.MaxLocalBytes <= 0 || c.lossConfirmed(crd) {
		return nil
	}
	if r.Locate != nil {
		if err := r.Locate(ctx, c.Name); err != nil {
			return fmt.Errorf("locate world: %w", err)
		}
	}
	ok, err := r.ensureCapacity(ctx, now, sum)
	if err != nil {
		return fmt.Errorf("ensure capacity: %w", err)
	}
	if !ok {
		r.log().Error("reaper: backup store full, world preserved", "server", c.Name)
		return errStoreFull
	}
	return nil
}

// reap holds the stopped world, writes and records its archive, then deletes the PVC and releases ownership in that order.
func (r *Reaper) reap(ctx context.Context, now time.Time, c Candidate, sum *Summary) error {
	held, release, err := r.Cluster.HoldWorld(ctx, c.Name)
	if err != nil {
		return fmt.Errorf("hold world: %w", err)
	}
	defer release()
	ctx = held

	// The volume and the revision are read under the lock, after which neither can change.
	crd, err := r.Cluster.Inspect(ctx, c.Name)
	if err != nil {
		return fmt.Errorf("inspect the held world: %w", err)
	}
	exists, err := r.Cluster.WorldExists(ctx, crd.PVC)
	if err != nil {
		return fmt.Errorf("look up world volume: %w", err)
	}
	if !exists {
		return r.reapNoWorld(ctx, now, c, crd, sum)
	}

	ref, offsite, err := r.ensureWorldArchive(ctx, now, c, crd, sum)
	discard := errors.Is(err, placement.ErrNodeLost) && c.lossConfirmed(crd)
	switch {
	case discard:
	case errors.Is(err, placement.ErrNodeLost):
		sum.AwaitingNode++
		r.log().Warn("reaper: world kept until its node returns or a platform Owner confirms the loss", "server", c.Name, "err", err)
		return nil
	case err != nil:
		return err
	case r.Cfg.RequireOffsite && !offsite:
		// With offsite enabled, retain the world until its archive has a recorded remote copy.
		sum.AwaitingOffsite++
		r.log().Info("reaper: world archived, kept until the archive's off-site copy is confirmed", "server", c.Name, "backup_ref", ref)
		return nil
	}

	// Delete only after archival or a confirmed loss, and while the world lock is still held.
	if err := context.Cause(ctx); err != nil {
		return fmt.Errorf("world no longer held: %w", err)
	}
	if err := r.Store.StartRemoval(ctx, c); err != nil {
		return err
	}
	if discard {
		r.log().Warn("reaper: deleting a world on a lost node without an archive", "server", c.Name)
		if err := r.Store.Audit(ctx, AuditRecord{Action: ActionDiscardWorld, ServerName: c.Name, FormerOwner: c.OwnerID}); err != nil {
			return fmt.Errorf("audit discard_world: %w", err)
		}
	}
	if err := r.Cluster.DeletePVC(ctx, crd.PVC); err != nil {
		// Keep the backup row on deletion failure so FreshBackup can resume without duplicating the archive.
		return fmt.Errorf("delete pvc: %w", err)
	}
	return r.finishReap(ctx, now, c, crd, ref, sum)
}

func (r *Reaper) finishReap(ctx context.Context, now time.Time, c Candidate, crd ServerCRD, ref string, sum *Summary) error {
	if c.retiring() {
		if err := r.retire(ctx, now, c, crd, sum); err != nil {
			return err
		}
	} else {
		if err := r.releaseWorld(ctx, now, c, crd); err != nil {
			return err
		}
		if err := r.Store.Audit(ctx, AuditRecord{Action: ActionReapWorld, ServerName: c.Name, FormerOwner: c.OwnerID}); err != nil {
			r.log().Error("reaper: audit reap_world failed", "server", c.Name, "err", err)
		}
	}

	sum.WorldsReaped++
	metrics.ReaperWorldsDeletedTotal.Inc()
	r.log().Info("reaper: world reaped", "server", c.Name, "former_owner", c.OwnerID, "backup_ref", ref)
	return nil
}

// reapNoWorld finishes an interrupted removal; otherwise it releases an owned empty server or resets its idle clock.
func (r *Reaper) reapNoWorld(ctx context.Context, now time.Time, c Candidate, crd ServerCRD, sum *Summary) error {
	if !c.RemovalStarted && !c.retiring() && c.OwnerID == "" {
		if err := r.Store.RestartClock(ctx, c.Name, now); err != nil {
			return fmt.Errorf("restart clock: %w", err)
		}
		return nil
	}
	if err := r.Store.StartRemoval(ctx, c); err != nil {
		return err
	}
	if c.RemovalStarted {
		return r.finishReap(ctx, now, c, crd, "recorded by an earlier run", sum)
	}
	if c.retiring() {
		return r.retire(ctx, now, c, crd, sum)
	}
	if err := r.releaseWorld(ctx, now, c, crd); err != nil {
		return err
	}
	if err := r.Store.Audit(ctx, AuditRecord{Action: ActionReapWorld, ServerName: c.Name, FormerOwner: c.OwnerID}); err != nil {
		r.log().Error("reaper: audit reap_world failed", "server", c.Name, "err", err)
	}
	r.log().Info("reaper: idle server released; it had no world to archive", "server", c.Name, "former_owner", c.OwnerID)
	return nil
}

func (r *Reaper) retire(ctx context.Context, now time.Time, c Candidate, crd ServerCRD, sum *Summary) error {
	if !c.RetireDelete {
		if err := r.releaseWorld(ctx, now, c, crd); err != nil {
			return err
		}
		if err := r.Store.Audit(ctx, AuditRecord{Action: ActionReleaseWorld, ServerName: c.Name, FormerOwner: c.OwnerID}); err != nil {
			r.log().Error("reaper: audit release_world failed", "server", c.Name, "err", err)
		}
		sum.Released++
		r.log().Info("reaper: server given up and released", "server", c.Name, "former_owner", c.OwnerID)
		return nil
	}
	volumes, err := r.Cluster.WorldVolumes(ctx, c.Name)
	if err != nil {
		return fmt.Errorf("list world volumes: %w", err)
	}
	if err := r.deleteVolumes(ctx, volumes); err != nil {
		return err
	}
	// Mark the row deleted last so interrupted retirement remains pending for the next run.
	if err := r.Cluster.DeleteServer(ctx, c.Name, crd.UID); err != nil {
		return fmt.Errorf("delete server: %w", err)
	}
	return r.deleteRow(ctx, now, c, sum)
}

func (r *Reaper) releaseWorld(ctx context.Context, now time.Time, c Candidate, crd ServerCRD) error {
	if err := r.Store.ReleaseWorld(ctx, c.Name, now, func(owner string) error {
		if owner != c.OwnerID {
			return fmt.Errorf("%w: server ownership changed before owner setting cleanup", ErrNotQuiet)
		}
		if owner == "" {
			return nil
		}
		return r.Cluster.ClearOwnerSettings(ctx, c.Name, crd.UID)
	}); err != nil {
		return fmt.Errorf("release world: %w", err)
	}
	return nil
}

func (r *Reaper) deleteVolumes(ctx context.Context, volumes []string) error {
	for _, volume := range volumes {
		if err := r.Cluster.DeletePVC(ctx, volume); err != nil {
			return fmt.Errorf("delete world volume %s: %w", volume, err)
		}
	}
	return nil
}

// forgetServer drops the row of a server without a CRD, and leftover volumes only once their removal had started, because no CRD remains to hold the world for archival.
func (r *Reaper) forgetServer(ctx context.Context, now time.Time, c Candidate, sum *Summary) error {
	volumes, err := r.Cluster.WorldVolumes(ctx, c.Name)
	if err != nil {
		return fmt.Errorf("list world volumes: %w", err)
	}
	switch {
	case c.retiring() && len(volumes) == 0:
		return r.deleteRow(ctx, now, c, sum)
	case c.RetireDelete && c.RemovalStarted:
		if err := r.deleteVolumes(ctx, volumes); err != nil {
			return err
		}
		return r.deleteRow(ctx, now, c, sum)
	case c.RetireDelete:
		return fmt.Errorf("its MinecraftServer is gone but the world volumes %v are still there; archive and remove them by hand to finish the deletion", volumes)
	case !c.retiring() && len(volumes) == 0:
		dropped, err := r.Store.DropUnmade(ctx, c.Name, now)
		if err != nil {
			return fmt.Errorf("drop the row of an unfinished creation: %w", err)
		}
		if dropped {
			r.log().Info("reaper: dropped a server whose creation was cut short", "server", c.Name, "owner", c.OwnerID)
			return nil
		}
	}
	r.log().Warn("reaper: CRD missing, skipping", "server", c.Name)
	return nil
}

func (r *Reaper) deleteRow(ctx context.Context, now time.Time, c Candidate, sum *Summary) error {
	if err := r.Store.DeleteServerRow(ctx, c.Name, now); err != nil {
		return fmt.Errorf("mark server deleted: %w", err)
	}
	if err := r.Store.Audit(ctx, AuditRecord{Action: ActionDeleteServer, ServerName: c.Name, FormerOwner: c.OwnerID}); err != nil {
		r.log().Error("reaper: audit delete_server failed", "server", c.Name, "err", err)
	}
	sum.ServersDeleted++
	r.log().Info("reaper: server deleted", "server", c.Name, "former_owner", c.OwnerID)
	return nil
}

// ensureCapacity audits and alerts each early eviction because it removes backups before normal expiry.
func (r *Reaper) ensureCapacity(ctx context.Context, now time.Time, sum *Summary) (bool, error) {
	used, err := r.Store.PresentBackupBytes(ctx)
	if err != nil {
		return false, err
	}
	if used < r.Cfg.MaxLocalBytes {
		return true, nil
	}
	r.log().Warn("reaper: backup store at capacity, evicting owners' backups early",
		"used", used, "max", r.Cfg.MaxLocalBytes)

	old, err := r.Store.EvictableBackups(ctx)
	if err != nil {
		return false, err
	}
	for _, b := range old {
		if used < r.Cfg.MaxLocalBytes {
			break
		}
		deleted, err := r.deleteBackup(ctx, now, b)
		if err != nil {
			r.log().Error("reaper: early-evict delete failed", "id", b.ID, "err", err)
			continue
		}
		if !deleted {
			continue
		}
		if err := r.Store.Audit(ctx, AuditRecord{Action: ActionEvictBackup, ServerName: b.ServerName}); err != nil {
			r.log().Error("reaper: audit evict failed", "id", b.ID, "err", err)
		}
		used -= b.SizeBytes
		sum.EvictedEarly++
		r.log().Warn("reaper: backup evicted early", "id", b.ID, "server", b.ServerName, "reason", b.Reason, "bytes", b.SizeBytes)
	}
	if used >= r.Cfg.MaxLocalBytes {
		r.log().Error("reaper: backup store still full; what remains are archives of reaped worlds, kept until they expire",
			"used", used, "max", r.Cfg.MaxLocalBytes)
	}
	return used < r.Cfg.MaxLocalBytes, nil
}

// maybeWarn sends one warning for the latest tier that is due and marks the earlier tiers with it.
func (r *Reaper) maybeWarn(ctx context.Context, now time.Time, remaining time.Duration, offs []time.Duration, c Candidate, sum *Summary) {
	due := 0
	for due < min(len(offs), MaxWarnings) && remaining < offs[due] {
		due++
	}
	if c.OwnerID == "" || due == 0 || !c.warnedAt(Tier(due-1)).IsZero() {
		return
	}
	if r.Warner == nil {
		r.log().Warn("reaper: warning suppressed — no warner wired", "server", c.Name, "owner", c.OwnerID, "remaining", remaining)
		return
	}
	if err := r.Warner.Warn(ctx, c.OwnerID, c.Name, remaining); err != nil {
		r.log().Warn("reaper: warn delivery failed; will retry next run", "server", c.Name, "err", err)
		return
	}
	for i := range due {
		if err := r.Store.MarkWarned(ctx, c.Name, Tier(i), now); err != nil {
			r.log().Error("reaper: mark warned failed", "server", c.Name, "err", err)
			return
		}
	}
	sum.Warned++
}

func (r *Reaper) expireBackups(ctx context.Context, now, asOf time.Time, sum *Summary) {
	exp, err := r.Store.ListExpiredBackups(ctx, asOf)
	if err != nil {
		r.log().Error("reaper: list expired backups", "err", err)
		sum.ExpireFailed++
		return
	}
	for _, b := range exp {
		deleted, err := r.deleteBackup(ctx, now, b)
		if err != nil {
			r.log().Error("reaper: delete expired backup", "id", b.ID, "err", err)
			sum.ExpireFailed++
			continue
		}
		if deleted {
			sum.BackupsExpired++
		}
	}
}

func (r *Reaper) deleteBackup(ctx context.Context, now time.Time, b StoredBackup) (bool, error) {
	return r.Store.DeleteBackup(ctx, b.ID, now, func() error {
		return r.Archiver.Delete(ctx, backup.ArchiveRef(b.BackupRef))
	})
}

func (r *Reaper) verifyBackups(ctx context.Context, now time.Time, sum *Summary) {
	if _, ok := r.Archiver.(backup.Verifier); !ok || r.Cfg.VerifyPerRun <= 0 {
		return
	}
	list, err := r.Store.BackupsToVerify(ctx, now.Add(-r.Cfg.VerifyEvery), r.Cfg.VerifyPerRun)
	if err != nil {
		r.log().Error("reaper: list backups to read back", "err", err)
		sum.VerifyFailed++
		return
	}
	for _, b := range list {
		if _, err := r.verifyOne(ctx, now, b.ID, b.BackupRef, b.SHA256, sum); err != nil {
			r.log().Error("reaper: read back archive", "id", b.ID, "server", b.ServerName, "err", err)
			sum.VerifyFailed++
		}
	}
}

// verifyOne distinguishes unreadable archives from confirmed corruption; backends without read-back support skip verification.
func (r *Reaper) verifyOne(ctx context.Context, now time.Time, id, ref, want string, sum *Summary) (bool, error) {
	v, ok := r.Archiver.(backup.Verifier)
	if !ok {
		return true, nil
	}
	got, err := v.Verify(ctx, backup.ArchiveRef(ref), want)
	switch {
	case errors.Is(err, backup.ErrCorrupt):
		sum.Corrupt++
		r.log().Error("reaper: archive is corrupt; it will not be reused or offered for restore", "id", id, "ref", ref, "err", err)
		if err := r.Store.MarkBackupCorrupt(ctx, id, now); err != nil {
			return false, fmt.Errorf("mark corrupt: %w", err)
		}
		return false, nil
	case err != nil:
		return false, err
	}
	if err := r.Store.MarkBackupVerified(ctx, id, got, now); err != nil {
		r.log().Error("reaper: record read-back", "id", id, "err", err)
	}
	sum.Verified++
	return true, nil
}

// sweepArchives removes stale partials and orphan archives only after retention; younger unrecorded archives remain reported.
func (r *Reaper) sweepArchives(ctx context.Context, now time.Time, sum *Summary) {
	sw, ok := r.Archiver.(backup.Sweeper)
	if !ok {
		return
	}
	refs, err := r.Store.LiveBackupRefs(ctx)
	if err != nil {
		// Without live references every archive would appear orphaned; skip sweeping if the query fails.
		r.log().Error("reaper: list recorded archives; sweep skipped", "err", err)
		sum.SweepFailed = true
		return
	}
	live := make(map[backup.ArchiveRef]bool, len(refs))
	for _, ref := range refs {
		live[backup.ArchiveRef(ref)] = true
	}
	res, err := sw.Sweep(ctx, func(ref backup.ArchiveRef) bool { return live[ref] },
		now.Add(-r.Cfg.PartialAfter), now.Add(-r.Cfg.Retention))
	if err != nil {
		r.log().Error("reaper: sweep archive store", "err", err)
		sum.SweepFailed = true
	}
	for _, p := range res.Removed {
		r.log().Info("reaper: removed leftover of an interrupted archive", "path", p)
	}
	sum.Swept += len(res.Removed)
	sum.OrphanArchives += len(res.Orphans)
	if len(res.Orphans) > 0 {
		r.log().Warn("reaper: archives no backup records are kept until they are older than the retention",
			"count", len(res.Orphans), "bytes", res.OrphanBytes, "first", res.Orphans[:min(len(res.Orphans), 5)])
	}
}
