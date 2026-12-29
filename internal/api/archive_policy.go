package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/reaper"
)

const archivePolicyTTL = 15 * time.Second

// ArchivePolicy prefers panel retention over host config.
type ArchivePolicy struct {
	Repo Repo
	Host reaper.Config
	// HostErr means felis.toml's [archive] is malformed and Host holds the defaults, by which no backup may be removed.
	HostErr   error
	HostAudit time.Duration

	mu     sync.Mutex
	at     time.Time
	cached *archivepolicy.Policy
	bad    error
}

// panel is nil when unset; with an error it is the last policy read, which may show limits and never remove anything.
func (p *ArchivePolicy) panel(ctx context.Context) (*archivepolicy.Policy, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.at) < archivePolicyTTL {
		return p.cached, p.bad
	}
	raw, err := p.Repo.GetSetting(ctx, archivepolicy.Key)
	if err != nil && !errors.Is(err, ErrNotFound) {
		log.Printf("api: read the retention policy: %v; %s", err, p.fallback())
		return p.cached, err
	}
	parsed, err := archivepolicy.Parse(raw)
	p.at, p.bad = time.Now(), err
	if err != nil {
		log.Printf("api: %v; %s", err, p.fallback())
		return p.cached, err
	}
	p.cached = parsed
	return parsed, nil
}

func (p *ArchivePolicy) fallback() string {
	if p.cached == nil {
		return "felis.toml's limits are shown and nothing is removed by age or number"
	}
	return "the last policy read is shown and nothing is removed by age or number"
}

func (p *ArchivePolicy) invalidate() {
	p.mu.Lock()
	p.at, p.cached = time.Time{}, nil
	p.mu.Unlock()
}

// Reaper returns the limits to show; what removes backups takes Limits.
func (p *ArchivePolicy) Reaper(ctx context.Context) reaper.Config {
	rc := p.Host
	if pol, _ := p.panel(ctx); pol != nil {
		pol.Apply(&rc)
	}
	return rc
}

// Limits returns an error while the panel's policy cannot be read.
func (p *ArchivePolicy) Limits(ctx context.Context) (reaper.Config, error) {
	pol, err := p.panel(ctx)
	if err != nil {
		return reaper.Config{}, err
	}
	rc := p.Host
	if pol != nil {
		pol.Apply(&rc)
	}
	return rc, nil
}

// Audit=0 retains all rows, also while the policy cannot be read.
func (p *ArchivePolicy) Audit(ctx context.Context) time.Duration {
	switch pol, err := p.panel(ctx); {
	case err != nil:
		return 0
	case pol != nil:
		return pol.Audit()
	}
	return p.HostAudit
}

// removalAt dates an announced idle removal; team mode removes no idle server.
func (a *API) removalAt(ctx context.Context, n *IdleNotice) (*time.Time, error) {
	if n == nil || a.ArchivePolicy == nil {
		return nil, nil
	}
	mode, err := a.effectiveMode(ctx)
	if err != nil || mode == ModeTeam {
		return nil, err
	}
	at := a.ArchivePolicy.Reaper(ctx).RemovalAt(n.LastActiveAt, n.NoticeAt)
	return &at, nil
}

func (a *API) backupCooldown(ctx context.Context) time.Duration {
	if a.ArchivePolicy != nil {
		return a.ArchivePolicy.Reaper(ctx).ManualCooldown
	}
	return a.BackupCooldown
}

func (a *API) backupStoreCap(ctx context.Context) int64 {
	if a.ArchivePolicy != nil {
		return a.ArchivePolicy.Reaper(ctx).MaxLocalBytes
	}
	return a.BackupStoreCap
}

type ArchivePolicyView struct {
	archivepolicy.Policy
	Source   string `json:"source"`
	Revision string `json:"revision"`
}

// storedArchivePolicy is nil when the panel has never saved the retention.
func (a *API) storedArchivePolicy(ctx context.Context) ([]byte, error) {
	raw, err := a.Repo.GetSetting(ctx, archivepolicy.Key)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return raw, err
}

func (a *API) archivePolicyView(ctx context.Context) (ArchivePolicyView, []byte, error) {
	raw, err := a.storedArchivePolicy(ctx)
	if err != nil {
		return ArchivePolicyView{}, nil, err
	}
	saved, err := archivepolicy.Parse(raw)
	if err != nil {
		return ArchivePolicyView{}, nil, newError(http.StatusInternalServerError, "archive_policy_unreadable",
			"the saved retention settings are unreadable, so no backup is removed; reset them: %v", err)
	}
	view := ArchivePolicyView{Source: "host", Policy: archivepolicy.FromConfig(a.ArchivePolicy.Host, a.ArchivePolicy.HostAudit)}
	if saved != nil {
		view.Policy, view.Source = *saved, "panel"
	}
	view.Revision = revisionOf(struct {
		archivepolicy.Policy
		Source string
	}{view.Policy, view.Source})
	return view, raw, nil
}

func (a *API) archivePolicyReady(w http.ResponseWriter, r *http.Request) bool {
	if a.ArchivePolicy == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "archive_policy_unavailable", "retention settings are not available on this install"))
		return false
	}
	return true
}

func (a *API) handleGetArchivePolicy(w http.ResponseWriter, r *http.Request) {
	if !a.archivePolicyReady(w, r) {
		return
	}
	view, _, err := a.archivePolicyView(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetArchivePolicy(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.archivePolicyReady(w, r) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	// Zero is a valid value of the pointer fields, so a request that leaves one out is refused.
	var body struct {
		archivepolicy.Policy
		ManualCooldownMinutes *int   `json:"manualCooldownMinutes"`
		ScheduledEveryHours   *int   `json:"scheduledEveryHours"`
		MaxStoreGiB           *int   `json:"maxStoreGiB"`
		AuditRetentionDays    *int   `json:"auditRetentionDays"`
		Revision              string `json:"revision"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.ManualCooldownMinutes == nil || body.ScheduledEveryHours == nil || body.MaxStoreGiB == nil || body.AuditRetentionDays == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request",
			"manualCooldownMinutes, scheduledEveryHours, maxStoreGiB and auditRetentionDays are required"))
		return
	}
	body.Policy.ManualCooldownMinutes, body.Policy.ScheduledEveryHours = *body.ManualCooldownMinutes, *body.ScheduledEveryHours
	body.Policy.MaxStoreGiB, body.Policy.AuditRetentionDays = *body.MaxStoreGiB, *body.AuditRetentionDays
	if err := body.Validate(); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "%v", err))
		return
	}
	current, stored, err := a.archivePolicyView(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != current.Revision {
		writeError(w, r, newError(http.StatusConflict, "conflict", "the retention settings changed; reload before saving"))
		return
	}
	a.writeArchivePolicy(w, r, stored, &body.Policy)
}

// handleClearArchivePolicy leaves the stored policy unparsed, so it also replaces an unreadable one.
func (a *API) handleClearArchivePolicy(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) || !a.archivePolicyReady(w, r) {
		return
	}
	stored, err := a.storedArchivePolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	a.writeArchivePolicy(w, r, stored, nil)
}

// writeArchivePolicy replaces the stored policy unless it changed; nil stores JSON null.
func (a *API) writeArchivePolicy(w http.ResponseWriter, r *http.Request, stored []byte, p *archivepolicy.Policy) {
	raw := []byte("null")
	rc := a.ArchivePolicy.Host
	if p != nil {
		var err error
		raw, err = json.Marshal(p)
		if err != nil {
			writeError(w, r, err)
			return
		}
		p.Apply(&rc)
	}
	change := SettingChange{Key: archivepolicy.Key, Expected: stored, Value: raw}
	if err := a.Repo.SetArchivePolicy(r.Context(), change, map[string]time.Duration{
		"manual":                   rc.ManualRetention,
		backupjob.ReasonPreRestore: rc.ManualRetention,
		backupjob.ReasonMigration:  rc.ManualRetention,
		backupjob.ReasonScheduled:  rc.ScheduledRetention,
		backupjob.ReasonTask:       rc.ScheduledRetention,
		reaper.ReasonInactive:      rc.Retention,
		reaper.ReasonReleased:      rc.Retention,
	}); err != nil {
		writeError(w, r, err)
		return
	}
	a.ArchivePolicy.invalidate()
	action := "platform.archive_policy"
	if p == nil {
		action = "platform.archive_policy.clear"
	}
	a.audit(r, action, "platform")
	view, _, err := a.archivePolicyView(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (p *PGRepo) SetArchivePolicy(ctx context.Context, change SettingChange, byReason map[string]time.Duration) error {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := compareAndSetSetting(ctx, tx, change); err != nil {
		return err
	}
	for reason, keep := range byReason {
		if _, err := tx.ExecContext(ctx,
			`UPDATE world_backups SET expires_at = created_at + make_interval(secs => $2)
			 WHERE status = 'present' AND reason = $1 AND expires_at < created_at + make_interval(secs => $2)`,
			reason, keep.Seconds()); err != nil {
			return err
		}
	}
	return tx.Commit()
}
