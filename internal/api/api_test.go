package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

const testRoot = "mc.example.net" // neutral; never a deployment domain

type fakeRepo struct {
	apiTokens    []fakeAPIToken
	bySub        map[string]*ServerRecord
	byName       map[string]*ServerRecord
	linked       map[string]bool
	quota        map[string]bool
	allowlist    map[string]map[string]bool // name -> user_id -> on list (web face)
	allowUUID    map[string]map[string]bool // name -> mc_uuid -> on list (UUID-keyed server_allowlist)
	allowEntries map[string][]AllowlistEntry
	allowlistErr error // forces ServerAllowlist to fail
	mine         map[string][]MyServerView
	owners       map[string]ServerOwnership // name -> claim state; unclaimed has empty OwnerID
	ownersErr    error
	noticeTo     map[string][]string
	noticeToErr  error
	claimOK      map[string]bool // name -> claim succeeds; absent name -> ErrNotFound
	assignOver   []QuotaExcess
	assignErr    error
	// claimQuotaRefuse refuses a name whose advisory pre-check already passed.
	claimQuotaRefuse       map[string]bool
	migrateQuotaRefuse     map[string]bool
	serverResources        map[string]ResourceSpec // cached resources
	resourceUpdates        map[string]ResourceSpec
	resizeErr              error // ResizeServer fails with it (a store outage)
	quotaChecked           []ResourceSpec
	auditMu                sync.Mutex
	audits                 []AuditEntry
	auditRows              []AuditRecord
	auditQuery             AuditQuery
	failAudit              error // Audit fails with it (a store outage)
	backupRequested        map[string]time.Time
	joins                  []string
	seeded                 map[string]bool   // name -> servers row exists
	aliases                map[string]string // subdomain -> bound server name
	seedErr                error
	owned                  map[string]fakeOwned
	linkCodes              map[string]fakeLinkCode // code -> pending binding
	links                  map[string]string       // mc_uuid -> user_id (mirrors UNIQUE(mc_uuid))
	linkAuthSource         map[string]string       // mc_uuid -> mojang|thirdparty
	backups                []fakeBackup
	backupListOpts         BackupListOpts          // the last AllBackups or BackupsForUser options
	staff                  map[string]*StaffUser   // username -> staff login row
	sessions               map[string]*fakeSession // token_hash -> session
	settings               map[string][]byte       // key -> jsonb value
	failSessionUser        error
	failTouchSession       error
	failRevokeOthers       error
	failMarkReauth         error
	failGetSetting         error
	failAdminExists        error // AdminExists fails with it (a store outage)
	failRedeemSetup        error
	failUserDetail         error
	otps                   map[string]*fakeEmailOTP
	otpSeq                 int                       // insertion order; a frozen clock mints several codes at one instant
	otpBudget              map[string]*fakeOTPBudget // keyed user|purpose
	opLogins               map[string]*fakeOpLogin
	setupTokens            map[string]fakeSetupToken
	blacklist              map[string]bool         // mc_uuid -> barred
	holds                  map[string]fakeDataHold // keyed by the held mc_uuid
	passkeyCreds           map[string]PasskeyCredential
	totps                  map[string]TOTPRecord
	ownerPasswords         map[string]string
	factorMu               sync.Mutex
	factorAttempts         map[string]fakeFactorAttempt
	deviceMu               sync.Mutex
	trustedDevices         map[string]*fakeTrustedDevice
	passkeyChallenges      map[string]*fakePasskeyChallenge
	discoverableChallenges map[string]*fakeDiscoverableChallenge // keyed by opaque handle
	discoverableFull       bool                                  // forces the capped-out path (ErrTooManyDiscoverableChallenges)
	seededUsers            []seededUser
	fakeQuotas             map[string]*QuotaView
	deletedIDs             map[string]bool // soft-deleted user ids, kept dead for the liveness guards
	pingErr                error           // returned by Ping
	migrations             map[string]*fakeMigration
	collabMu               sync.RWMutex
	collaborators          map[string]map[string]string // server -> userID -> role
}

type fakePasskeyChallenge struct {
	id          string
	userID      string
	purpose     string
	sessionData []byte
	expiresAt   time.Time
	consumed    bool
	createdAt   time.Time
	challenge   string // set on email-first login rows only
	source      string
}

type fakeDiscoverableChallenge struct {
	sessionData []byte
	expiresAt   time.Time
	consumed    bool
	source      string
}

type fakeDataHold struct {
	id        string
	username  string
	dataRef   string
	expiresAt time.Time
}

type fakeOTPBudget struct {
	windowStart time.Time
	failures    int
}

func (f *fakeRepo) OTPLockedUntil(_ context.Context, userID, purpose string, now time.Time) (time.Time, error) {
	b := f.otpBudget[userID+"|"+purpose]
	if b == nil {
		return time.Time{}, nil
	}
	return otpLockEnd(b.windowStart, b.failures, now), nil
}

// chargeOTP charges one wrong guess to each open code and to the (user, purpose) budget.
func (f *fakeRepo) chargeOTP(open []*fakeEmailOTP, userID, purpose string, now time.Time) error {
	for _, o := range open {
		o.attempts++
	}
	key := userID + "|" + purpose
	b := f.otpBudget[key]
	if b == nil || !b.windowStart.Add(otpFailureWindow).After(now) {
		b = &fakeOTPBudget{windowStart: now}
		f.otpBudget[key] = b
	}
	b.failures++
	if b.failures == otpFailureBudget {
		return &OTPAccountLockedError{Until: b.windowStart.Add(otpFailureWindow), JustLocked: true}
	}
	return ErrOTPInvalid
}

type fakeEmailOTP struct {
	id        string
	userID    string
	email     string
	codeHash  string
	purpose   string
	attempts  int
	expiresAt time.Time
	consumed  bool
	createdAt time.Time
	seq       int
}

type fakeSession struct {
	userID    string
	expiresAt time.Time
	revoked   bool
	lastSeen  time.Time // zero reads as "seen now"
	createdAt time.Time
	userAgent string
	clientIP  string
	touches   int
	reauthAt  time.Time // zero = never reauthenticated
}

type fakeBackup struct {
	view   BackupView
	ref    string
	sha256 string
}

type fakeLinkCode struct {
	mcUUID     string
	authSource string
	expiresAt  time.Time
}

type fakeOpLogin struct {
	id        string
	userID    string
	email     string
	status    string
	consumed  bool
	expiresAt time.Time
	createdAt time.Time
	clientIP  string
	userAgent string
}

type fakeSetupToken struct {
	TokenHash, UserID string
	ExpiresAt         time.Time
	ConsumedAt        time.Time
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		bySub: map[string]*ServerRecord{}, byName: map[string]*ServerRecord{},
		linked: map[string]bool{}, quota: map[string]bool{},
		allowlist: map[string]map[string]bool{}, allowUUID: map[string]map[string]bool{},
		allowEntries: map[string][]AllowlistEntry{},
		mine:         map[string][]MyServerView{},
		owners:       map[string]ServerOwnership{},
		claimOK:      map[string]bool{}, claimQuotaRefuse: map[string]bool{},
		serverResources: map[string]ResourceSpec{}, resourceUpdates: map[string]ResourceSpec{},
		seeded: map[string]bool{}, aliases: map[string]string{},
		owned:     map[string]fakeOwned{},
		linkCodes: map[string]fakeLinkCode{}, links: map[string]string{},
		linkAuthSource:    map[string]string{},
		staff:             map[string]*StaffUser{},
		sessions:          map[string]*fakeSession{},
		settings:          map[string][]byte{},
		otps:              map[string]*fakeEmailOTP{},
		otpBudget:         map[string]*fakeOTPBudget{},
		opLogins:          map[string]*fakeOpLogin{},
		setupTokens:       map[string]fakeSetupToken{},
		blacklist:         map[string]bool{},
		holds:             map[string]fakeDataHold{},
		passkeyCreds:      map[string]PasskeyCredential{},
		passkeyChallenges: map[string]*fakePasskeyChallenge{},

		discoverableChallenges: map[string]*fakeDiscoverableChallenge{},
		fakeQuotas:             map[string]*QuotaView{},
		migrations:             map[string]*fakeMigration{},
		deletedIDs:             map[string]bool{},
		collaborators:          map[string]map[string]string{},
	}
}

func (f *fakeRepo) ServerBySubdomain(_ context.Context, s string) (*ServerRecord, error) {
	if r, ok := f.bySub[s]; ok {
		return r, nil
	}
	return nil, ErrNotFound
}
func (f *fakeRepo) ServerByName(_ context.Context, n string) (*ServerRecord, error) {
	f.collabMu.RLock()
	defer f.collabMu.RUnlock()
	if r, ok := f.byName[n]; ok {
		cp := *r
		return &cp, nil
	}
	return nil, ErrNotFound
}
func (f *fakeRepo) IsLinked(_ context.Context, u string) (bool, error) { return f.linked[u], nil }

func (f *fakeRepo) QuotaCheck(_ context.Context, userID string, _ string, incoming ResourceSpec) (bool, error) {
	f.quotaChecked = append(f.quotaChecked, incoming)
	return f.quota[userID], nil
}

func (f *fakeRepo) UpdateServerResources(ctx context.Context, name string, cpu, mem, stor int) error {
	if err := ctx.Err(); err != nil {
		return err // as the database driver refuses a done context
	}
	f.resourceUpdates[name] = ResourceSpec{CPUMilli: cpu, MemoryMB: mem, StorageMB: stor}
	return nil
}

func (f *fakeRepo) UpdateUnownedServerResources(ctx context.Context, name string, cpu, mem, stor int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rec, ok := f.byName[name]; ok && rec.OwnerID != "" {
		return nil
	}
	f.resourceUpdates[name] = ResourceSpec{CPUMilli: cpu, MemoryMB: mem, StorageMB: stor}
	return nil
}

func (f *fakeRepo) ResizeServer(_ context.Context, name string, next ResourceSpec, policy ResizePolicy) (ResourceSpec, error) {
	if err := validResizePolicy(policy); err != nil {
		return ResourceSpec{}, err
	}
	if f.resizeErr != nil {
		return ResourceSpec{}, f.resizeErr
	}
	rec, ok := f.byName[name]
	if !ok {
		return ResourceSpec{}, nil
	}
	prev := f.serverResources[name]
	if o, hasOwned := f.owned[name]; hasOwned && prev == (ResourceSpec{}) {
		prev = o.res
	}
	if rec.OwnerID == "" {
		if policy != ResizePolicyAdmin {
			return ResourceSpec{}, ErrQuotaExceeded
		}
		f.resourceUpdates[name] = next
		return prev, nil
	}
	caps, source := f.fakeCaps(rec.OwnerID)
	switch {
	case source != "":
		var maxCPU sql.NullInt64
		if caps.MaxCPUMilli != nil {
			maxCPU = sql.NullInt64{Int64: int64(*caps.MaxCPUMilli), Valid: true}
		}
		needCPU, err := resizeNeedsCPU(quotaCaps{MaxCPU: maxCPU, Source: source}, prev, next, policy)
		if err != nil {
			return ResourceSpec{}, err
		}
		if needCPU {
			return ResourceSpec{}, ErrCPUQuotaRequired
		}
		if resizeGrowsAny(prev, next) {
			f.quotaChecked = append(f.quotaChecked, next)
			u := f.usage(rec.OwnerID, name)
			if !capFits(caps.MaxCPUMilli, u.CPUMilli, next.CPUMilli) ||
				!capFits(caps.MaxMemoryMB, u.MemoryMB, next.MemoryMB) ||
				(caps.MaxStorageGB != nil && u.StorageMB+next.StorageMB > *caps.MaxStorageGB*1024) {
				return ResourceSpec{}, ErrQuotaExceeded
			}
		}
	default:
		if allow, hasLegacy := f.quota[rec.OwnerID]; hasLegacy {
			if resizeGrowsAny(prev, next) {
				f.quotaChecked = append(f.quotaChecked, next)
				if !allow {
					return ResourceSpec{}, ErrQuotaExceeded
				}
			}
		} else if policy == ResizePolicyStandard && resizeExpandsWithoutQuota(prev, next) {
			return ResourceSpec{}, ErrQuotaExceeded
		}
	}
	f.resourceUpdates[name] = next
	if o, hasOwned := f.owned[name]; hasOwned {
		o.res = next
		f.owned[name] = o
	}
	return prev, nil
}

func (f *fakeRepo) CreateLinkCode(_ context.Context, code, mcUUID, authSource string, expiresAt time.Time) error {
	f.linkCodes[code] = fakeLinkCode{mcUUID: mcUUID, authSource: authSource, expiresAt: expiresAt}
	return nil
}

func (f *fakeRepo) VerifyLinkCode(_ context.Context, userID, code string, now time.Time) (string, string, error) {
	rec, ok := f.linkCodes[code]
	if !ok || !rec.expiresAt.After(now) {
		return "", "", ErrLinkCodeInvalid
	}
	if existing, ok := f.links[rec.mcUUID]; ok && existing != userID {
		// A soft-deleted link can be taken over; a disabled one stays a conflict (takeover would bypass the lockout).
		if !f.seededDeleted(existing) {
			delete(f.linkCodes, code)
			return "", "", ErrConflict
		}
	}
	f.links[rec.mcUUID] = userID
	f.linkAuthSource[rec.mcUUID] = rec.authSource
	f.linked[userID] = true
	delete(f.linkCodes, code)
	return rec.mcUUID, rec.authSource, nil
}

// RedeemPlayerBindCode diverges from PG on an orphan link (its users row gone), which the FK makes unreachable in production.
func (f *fakeRepo) RedeemPlayerBindCode(_ context.Context, newUserID, code string, now time.Time) (string, string, string, error) {
	rec, ok := f.linkCodes[code]
	if !ok || !rec.expiresAt.After(now) {
		return "", "", "", ErrLinkCodeInvalid
	}
	if existing, ok := f.links[rec.mcUUID]; ok {
		for _, u := range f.staff { // resolve the linked identity to check its role
			if u.ID == existing && u.Role != "user" {
				return "", "", "", ErrPlayerBindForbidden
			}
		}
		if f.seededDead(existing) {
			return "", "", "", ErrPlayerAccountRetired
		}
		delete(f.linkCodes, code)
		return existing, rec.mcUUID, rec.authSource, nil
	}
	if u, exists := f.staff[rec.mcUUID]; exists {
		if u.Role != "user" {
			return "", "", "", ErrPlayerBindForbidden
		}
		return "", "", "", ErrPlayerAccountRetired
	}
	f.staff[rec.mcUUID] = &StaffUser{ID: newUserID, Username: rec.mcUUID, Role: "user"}
	f.links[rec.mcUUID] = newUserID
	f.linkAuthSource[rec.mcUUID] = rec.authSource
	f.linked[newUserID] = true
	delete(f.linkCodes, code)
	return newUserID, rec.mcUUID, rec.authSource, nil
}

func (f *fakeRepo) CreateEmailOTP(_ context.Context, id, userID, email, codeHash, purpose string, expiresAt time.Time) error {
	for k, o := range f.otps {
		if o.userID == userID && o.purpose == purpose && !o.consumed {
			delete(f.otps, k)
		}
	}
	f.otpSeq++
	f.otps[id] = &fakeEmailOTP{
		id: id, userID: userID, email: email, codeHash: codeHash, purpose: purpose,
		expiresAt: expiresAt, createdAt: expiresAt, // createdAt proxy: constant TTL ⇒ later expiry == later creation
		seq: f.otpSeq,
	}
	return nil
}

func (f *fakeRepo) AddLoginEmailOTP(_ context.Context, id, userID, email, codeHash, purpose string, now, expiresAt time.Time) error {
	var live []*fakeEmailOTP
	for k, o := range f.otps {
		if o.userID != userID || o.purpose != purpose || o.consumed {
			continue
		}
		if !o.expiresAt.After(now) {
			delete(f.otps, k)
			continue
		}
		live = append(live, o)
	}
	sort.Slice(live, func(i, j int) bool { return live[i].seq > live[j].seq })
	for _, o := range live[min(len(live), otpLiveLoginCodes-1):] {
		delete(f.otps, o.id)
	}
	f.otpSeq++
	f.otps[id] = &fakeEmailOTP{
		id: id, userID: userID, email: email, codeHash: codeHash, purpose: purpose,
		expiresAt: expiresAt, createdAt: now, seq: f.otpSeq,
	}
	return nil
}

func (f *fakeRepo) VerifyEmailOTP(_ context.Context, userID, purpose, codeHash string, now time.Time) (string, error) {
	var live *fakeEmailOTP
	for _, o := range f.otps { // newest live (user, purpose)
		if o.userID != userID || o.purpose != purpose || o.consumed {
			continue
		}
		if live == nil || o.createdAt.After(live.createdAt) {
			live = o
		}
	}
	if live == nil {
		return "", ErrOTPInvalid
	}
	if !live.expiresAt.After(now) {
		return "", ErrOTPInvalid
	}
	if until, _ := f.OTPLockedUntil(context.Background(), userID, purpose, now); !until.IsZero() {
		return "", &OTPAccountLockedError{Until: until}
	}
	if live.attempts >= otpMaxAttempts {
		return "", ErrOTPLocked
	}
	if live.codeHash != codeHash {
		return "", f.chargeOTP([]*fakeEmailOTP{live}, userID, purpose, now)
	}
	// Another verified holder of the address yields ErrEmailTaken and leaves the code live.
	for _, u := range f.staff {
		if u.ID != userID && u.EmailVerified && strings.EqualFold(u.Email, live.email) {
			return "", ErrEmailTaken
		}
	}
	live.consumed = true
	for _, u := range f.staff { // flip the user row verified (UPDATE users ...)
		if u.ID == userID {
			u.Email = live.email
			u.EmailVerified = true
		}
	}
	return live.email, nil
}
func (f *fakeRepo) SetUserEmail(_ context.Context, userID, email string) error {
	for _, u := range f.staff { // record + clear verified (proves nothing) — mirrors PGRepo
		if u.ID == userID {
			u.Email = email
			u.EmailVerified = false
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeRepo) CreatePasskeyChallenge(_ context.Context, id, userID, purpose string, sessionData []byte, expiresAt time.Time) error {
	for k, c := range f.passkeyChallenges { // supersede all prior (DELETE ... user_id=$1 AND purpose=$2)
		if c.userID == userID && c.purpose == purpose {
			delete(f.passkeyChallenges, k)
		}
	}
	f.passkeyChallenges[id] = &fakePasskeyChallenge{
		id: id, userID: userID, purpose: purpose, sessionData: sessionData,
		expiresAt: expiresAt, createdAt: expiresAt, // createdAt proxy: constant TTL ⇒ later expiry == later creation
	}
	return nil
}

func (f *fakeRepo) AddPasskeyLoginChallenge(_ context.Context, id, userID, purpose, source, challenge string, sessionData []byte, now, expiresAt time.Time) error {
	fromSource := 0
	for k, c := range f.passkeyChallenges {
		if c.userID == userID && c.purpose == purpose && (c.consumed || !c.expiresAt.After(now)) {
			delete(f.passkeyChallenges, k)
			continue
		}
		if c.source == source && !c.consumed && c.expiresAt.After(now) {
			fromSource++
		}
	}
	if fromSource >= maxLiveChallengesPerSource {
		return ErrTooManyPasskeyChallenges
	}
	f.passkeyChallenges[id] = &fakePasskeyChallenge{
		id: id, userID: userID, purpose: purpose, sessionData: sessionData,
		expiresAt: expiresAt, createdAt: now, challenge: challenge, source: source,
	}
	return nil
}
func (f *fakeRepo) ConsumePasskeyLoginChallenge(_ context.Context, userID, purpose, challenge string, now time.Time) ([]byte, error) {
	for _, c := range f.passkeyChallenges {
		if c.userID != userID || c.purpose != purpose || c.challenge != challenge || c.consumed {
			continue
		}
		if !c.expiresAt.After(now) {
			return nil, ErrPasskeyChallengeInvalid
		}
		c.consumed = true
		return c.sessionData, nil
	}
	return nil, ErrPasskeyChallengeInvalid
}
func (f *fakeRepo) ConsumePasskeyChallengeByUser(_ context.Context, userID, purpose string, now time.Time) ([]byte, error) {
	var live *fakePasskeyChallenge
	for _, c := range f.passkeyChallenges { // newest live (user, purpose)
		if c.userID != userID || c.purpose != purpose || c.consumed {
			continue
		}
		if live == nil || c.createdAt.After(live.createdAt) {
			live = c
		}
	}
	if live == nil || !live.expiresAt.After(now) {
		return nil, ErrPasskeyChallengeInvalid
	}
	live.consumed = true
	return live.sessionData, nil
}

func (f *fakeRepo) CreateDiscoverableChallenge(_ context.Context, id, source string, sessionData []byte, now, expiresAt time.Time) error {
	if f.discoverableFull {
		return ErrTooManyPasskeyChallenges
	}
	fromSource := 0
	for k, c := range f.discoverableChallenges {
		if c.consumed || !c.expiresAt.After(now) {
			delete(f.discoverableChallenges, k)
			continue
		}
		if c.source == source {
			fromSource++
		}
	}
	if fromSource >= maxLiveChallengesPerSource {
		return ErrTooManyPasskeyChallenges
	}
	f.discoverableChallenges[id] = &fakeDiscoverableChallenge{sessionData: sessionData, expiresAt: expiresAt, source: source}
	return nil
}
func (f *fakeRepo) ConsumeDiscoverableChallenge(_ context.Context, id string, now time.Time) ([]byte, error) {
	c, ok := f.discoverableChallenges[id]
	if !ok || c.consumed || !c.expiresAt.After(now) {
		return nil, ErrPasskeyChallengeInvalid
	}
	c.consumed = true
	return c.sessionData, nil
}

func (f *fakeRepo) CreatePasskeyCredential(_ context.Context, c PasskeyCredential) error {
	for _, ex := range f.passkeyCreds {
		if ex.CredentialID == c.CredentialID {
			return ErrConflict
		}
	}
	f.passkeyCreds[c.ID] = c
	return nil
}

// PasskeyCredentialsForUser breaks timestamp ties by ID because the fixture clock is frozen.
func (f *fakeRepo) PasskeyCredentialsForUser(_ context.Context, userID string) ([]PasskeyCredential, error) {
	var out []PasskeyCredential
	for _, c := range f.passkeyCreds {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (f *fakeRepo) DeletePasskeyCredential(_ context.Context, userID, id string) error {
	c, ok := f.passkeyCreds[id]
	if !ok || c.UserID != userID {
		return ErrNotFound
	}
	total := 0
	for _, other := range f.passkeyCreds {
		if other.UserID == userID {
			total++
		}
	}
	verified := false
	for _, u := range f.staff {
		if u.ID == userID {
			verified = u.EmailVerified
		}
	}
	if total == 1 && !verified {
		totp, ok := f.totps[userID]
		hasTOTP := ok && !totp.Pending
		role := ""
		for _, u := range f.staff {
			if u.ID == userID {
				role = u.Role
			}
		}
		hasPw := isOwnerRole(role) && f.ownerPasswords[userID] != "" &&
			parseOwnerPasswordFallbackSetting(f.settings[ownerPasswordFallbackSettingKey])
		if !hasTOTP && !hasPw {
			return ErrLastPasskey
		}
	}
	delete(f.passkeyCreds, id)
	return nil
}

func (f *fakeRepo) DeleteAllPasskeyCredentialsForUser(_ context.Context, userID string) error {
	for id, c := range f.passkeyCreds {
		if c.UserID == userID {
			delete(f.passkeyCreds, id)
		}
	}
	return nil
}

func (f *fakeRepo) UpsertPendingTOTP(_ context.Context, userID string, secretEnc []byte, now time.Time) error {
	if f.totps == nil {
		f.totps = make(map[string]TOTPRecord)
	}
	if existing, ok := f.totps[userID]; ok && !existing.Pending {
		return ErrTOTPAlreadyEnabled
	}
	cp := append([]byte(nil), secretEnc...)
	f.totps[userID] = TOTPRecord{UserID: userID, SecretEnc: cp, Pending: true, LastUsedStep: -1, CreatedAt: now}
	return nil
}

func (f *fakeRepo) GetTOTP(_ context.Context, userID string) (TOTPRecord, error) {
	rec, ok := f.totps[userID]
	if !ok {
		return TOTPRecord{}, ErrNotFound
	}
	return rec, nil
}

func (f *fakeRepo) ConfirmTOTP(_ context.Context, userID string, step int64, now time.Time) error {
	rec, ok := f.totps[userID]
	if !ok || !rec.Pending {
		return ErrNotFound
	}
	rec.Pending = false
	rec.LastUsedStep = step
	t := now
	rec.ConfirmedAt = &t
	f.totps[userID] = rec
	return nil
}

func (f *fakeRepo) ConsumeTOTPStep(_ context.Context, userID string, step int64) (bool, error) {
	rec, ok := f.totps[userID]
	if !ok || rec.Pending || rec.LastUsedStep >= step {
		return false, nil
	}
	rec.LastUsedStep = step
	f.totps[userID] = rec
	return true, nil
}

func (f *fakeRepo) DeleteTOTP(_ context.Context, userID string) error {
	delete(f.totps, userID)
	return nil
}

func (f *fakeRepo) ListAllTOTPRecords(_ context.Context) ([]TOTPRecord, error) {
	out := make([]TOTPRecord, 0, len(f.totps))
	for _, rec := range f.totps {
		out = append(out, rec)
	}
	return out, nil
}

func (f *fakeRepo) UpdateTOTPSecretEnc(_ context.Context, userID string, secretEnc []byte) error {
	if rec, ok := f.totps[userID]; ok {
		rec.SecretEnc = append([]byte(nil), secretEnc...)
		f.totps[userID] = rec
	}
	return nil
}

func (f *fakeRepo) GetOwnerPasswordHash(_ context.Context, userID string) (string, error) {
	return f.ownerPasswords[userID], nil
}

type fakeTrustedDevice struct {
	id         string
	userID     string
	createdAt  time.Time
	lastUsedAt time.Time
	expiresAt  time.Time
	revoked    bool
}

type fakeFactorAttempt struct {
	windowStart time.Time
	attempts    int
}

func (f *fakeRepo) SetOwnerPasswordFallback(_ context.Context, userID, hash string, enabled bool) error {
	if enabled && hash == "" {
		return errors.New("owner password hash must be non-empty when enabling")
	}
	role := ""
	for _, u := range f.staff {
		if u.ID == userID {
			role = u.Role
			break
		}
	}
	if !isOwnerRole(role) || f.deletedIDs[userID] {
		return ErrNotFound
	}
	if f.ownerPasswords == nil {
		f.ownerPasswords = make(map[string]string)
	}
	if f.settings == nil {
		f.settings = make(map[string][]byte)
	}
	flagEnabled := enabled
	if enabled {
		f.ownerPasswords[userID] = hash
	} else {
		delete(f.ownerPasswords, userID)
		flagEnabled = false
		for _, u := range f.staff {
			if isOwnerRole(u.Role) && !f.deletedIDs[u.ID] && f.ownerPasswords[u.ID] != "" {
				flagEnabled = true
				break
			}
		}
	}
	f.settings[ownerPasswordFallbackSettingKey] = encodeOwnerPasswordFallbackSetting(flagEnabled)
	return nil
}

func (f *fakeRepo) ReserveFactorAttempt(_ context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (bool, time.Duration, error) {
	f.factorMu.Lock()
	defer f.factorMu.Unlock()
	if f.factorAttempts == nil {
		f.factorAttempts = make(map[string]fakeFactorAttempt)
	}
	cutoff := now.Add(-window)
	rec, ok := f.factorAttempts[bucketKey]
	if !ok || !rec.windowStart.After(cutoff) {
		f.factorAttempts[bucketKey] = fakeFactorAttempt{windowStart: now, attempts: 1}
		return true, 0, nil
	}
	if rec.attempts < maxAttempts {
		rec.attempts++
		f.factorAttempts[bucketKey] = rec
		return true, 0, nil
	}
	rec.attempts = maxAttempts + 1
	f.factorAttempts[bucketKey] = rec
	wait := rec.windowStart.Add(window).Sub(now)
	if wait < time.Second {
		wait = time.Second
	}
	return false, wait, nil
}

func (f *fakeRepo) RefundFactorAttempt(_ context.Context, bucketKey string) error {
	f.factorMu.Lock()
	defer f.factorMu.Unlock()
	if rec, ok := f.factorAttempts[bucketKey]; ok && rec.attempts > 0 {
		rec.attempts--
		f.factorAttempts[bucketKey] = rec
	}
	return nil
}

func (f *fakeRepo) ClearFactorAttempt(_ context.Context, bucketKey string) error {
	f.factorMu.Lock()
	defer f.factorMu.Unlock()
	delete(f.factorAttempts, bucketKey)
	return nil
}

func (f *fakeRepo) UpsertTrustedDevice(_ context.Context, userID, deviceID string, now, expiresAt time.Time, maxActive int) error {
	if maxActive <= 0 {
		return errors.New("maxActive must be positive")
	}
	f.deviceMu.Lock()
	defer f.deviceMu.Unlock()
	if f.trustedDevices == nil {
		f.trustedDevices = make(map[string]*fakeTrustedDevice)
	}
	if d, ok := f.trustedDevices[deviceID]; ok && d.userID == userID && !d.revoked && d.expiresAt.After(now) {
		d.lastUsedAt = now
		d.expiresAt = expiresAt
		return nil
	}
	var live []*fakeTrustedDevice
	for id, d := range f.trustedDevices {
		if d.userID != userID {
			continue
		}
		if d.revoked || !d.expiresAt.After(now) {
			delete(f.trustedDevices, id)
			continue
		}
		live = append(live, d)
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].lastUsedAt.Equal(live[j].lastUsedAt) {
			return live[i].lastUsedAt.After(live[j].lastUsedAt)
		}
		return live[i].id > live[j].id
	})
	for i := maxActive - 1; i < len(live); i++ {
		live[i].revoked = true
	}
	f.trustedDevices[deviceID] = &fakeTrustedDevice{
		id: deviceID, userID: userID, createdAt: now, lastUsedAt: now, expiresAt: expiresAt,
	}
	return nil
}

func (f *fakeRepo) IsTrustedDeviceActive(_ context.Context, userID, deviceID string, now time.Time) (bool, error) {
	f.deviceMu.Lock()
	defer f.deviceMu.Unlock()
	d, ok := f.trustedDevices[deviceID]
	if !ok || d.userID != userID || d.revoked || !d.expiresAt.After(now) {
		return false, nil
	}
	if f.deletedIDs[userID] {
		return false, nil
	}
	for _, su := range f.seededUsers {
		if su.view.ID == userID && su.view.Disabled {
			return false, nil
		}
	}
	return true, nil
}

func (f *fakeRepo) revokeTrustedDevicesLocked(userID, keepDeviceID string) {
	for _, d := range f.trustedDevices {
		if d.userID == userID && (keepDeviceID == "" || d.id != keepDeviceID) {
			d.revoked = true
		}
	}
}

func (f *fakeRepo) RevokeTrustedDevices(_ context.Context, userID, keepDeviceID string, _ time.Time) error {
	f.deviceMu.Lock()
	defer f.deviceMu.Unlock()
	f.revokeTrustedDevicesLocked(userID, keepDeviceID)
	return nil
}

func (f *fakeRepo) AdvanceCredentialSignCount(_ context.Context, credentialID string, newSignCount uint32, usedAt time.Time) error {
	for id, c := range f.passkeyCreds {
		if c.CredentialID == credentialID {
			c.SignCount = max(c.SignCount, newSignCount)
			t := usedAt
			c.LastUsedAt = &t
			f.passkeyCreds[id] = c
			return nil
		}
	}
	return nil
}

// fakePasskeyVerifier returns canned results without performing cryptographic verification.
type fakePasskeyVerifier struct {
	options                json.RawMessage
	credential             VerifiedCredential
	unverifiedRegistration bool
	assertion              VerifiedAssertion
	failErr                error
	beginLoginErr          error
	lastUser               PasskeyUser
	lastSession            []byte
	loginSession           []byte // when set, BeginLogin returns it instead of the per-user marker
	discoverableUserHandle []byte // handle fed to the FinishDiscoverableLogin resolver
}

func (v *fakePasskeyVerifier) BeginRegistration(user PasskeyUser) (json.RawMessage, []byte, error) {
	v.lastUser = user
	opts := v.options
	if opts == nil {
		opts = json.RawMessage(`{"publicKey":{"challenge":"ZmFrZQ"}}`)
	}
	return opts, []byte("session:" + user.ID), nil
}

func (v *fakePasskeyVerifier) FinishRegistration(user PasskeyUser, sessionData []byte, _ io.Reader) (VerifiedCredential, error) {
	v.lastUser = user
	v.lastSession = sessionData
	if v.failErr != nil {
		return VerifiedCredential{}, v.failErr
	}
	c := v.credential
	if !v.unverifiedRegistration {
		c.UserVerified = true
	}
	return c, nil
}

func (v *fakePasskeyVerifier) BeginLogin(user PasskeyUser) (json.RawMessage, []byte, error) {
	v.lastUser = user
	if v.beginLoginErr != nil {
		return nil, nil, v.beginLoginErr
	}
	opts := v.options
	if opts == nil {
		opts = json.RawMessage(`{"publicKey":{"challenge":"YXNzZXJ0"}}`)
	}
	if v.loginSession != nil {
		return opts, v.loginSession, nil
	}
	return opts, []byte("login-session:" + user.ID), nil
}

func (v *fakePasskeyVerifier) FinishLogin(user PasskeyUser, sessionData []byte, _ io.Reader) (VerifiedAssertion, error) {
	v.lastUser = user
	v.lastSession = sessionData
	if v.failErr != nil {
		return VerifiedAssertion{}, v.failErr
	}
	return v.assertion, nil
}

func (v *fakePasskeyVerifier) BeginDiscoverableLogin() (json.RawMessage, []byte, error) {
	if v.beginLoginErr != nil {
		return nil, nil, v.beginLoginErr
	}
	opts := v.options
	if opts == nil {
		opts = json.RawMessage(`{"publicKey":{"challenge":"ZGlzYw"}}`)
	}
	return opts, []byte("disc-session"), nil
}

func (v *fakePasskeyVerifier) FinishDiscoverableLogin(resolveUser func([]byte) (PasskeyUser, error), sessionData []byte, _ io.Reader) (VerifiedAssertion, error) {
	v.lastSession = sessionData
	if v.failErr != nil {
		return VerifiedAssertion{}, v.failErr
	}
	u, err := resolveUser(v.discoverableUserHandle)
	if err != nil {
		return VerifiedAssertion{}, err
	}
	v.lastUser = u
	return v.assertion, nil
}

func (f *fakeRepo) UserInAllowlist(_ context.Context, n, u string) (bool, error) {
	return f.allowlist[n][u], nil
}
func (f *fakeRepo) UUIDInAllowlist(_ context.Context, n, uuid string) (bool, error) {
	return f.allowUUID[n][uuid], nil
}
func (f *fakeRepo) ServerAllowlist(_ context.Context, n string) ([]AllowlistEntry, error) {
	if f.allowlistErr != nil {
		return nil, f.allowlistErr
	}
	return append([]AllowlistEntry{}, f.allowEntries[n]...), nil
}
func (f *fakeRepo) SetAllowlistWake(_ context.Context, n, uuid string, canWake bool) error {
	for i := range f.allowEntries[n] {
		if f.allowEntries[n][i].MCUUID == uuid {
			f.allowEntries[n][i].CanWake = canWake
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeRepo) RequestRetire(_ context.Context, n string, del bool) (RetireState, error) {
	rec, ok := f.byName[n]
	if !ok {
		return RetireState{}, ErrNotFound
	}
	if rec.Retire == nil {
		rec.Retire = &RetireState{RequestedAt: time.Date(2026, 9, 27, 12, 0, 0, 0, time.UTC)}
	}
	rec.Retire.Delete = rec.Retire.Delete || del
	return *rec.Retire, nil
}
func (f *fakeRepo) CancelRetire(_ context.Context, n string, mayCancelDelete bool) error {
	rec, ok := f.byName[n]
	if !ok {
		return ErrNotFound
	}
	if rec.Retire != nil && rec.Retire.Delete && !mayCancelDelete {
		return ErrConflict
	}
	rec.Retire = nil
	return nil
}
func (f *fakeRepo) UserByMCUUID(_ context.Context, uuid string) (string, error) {
	if u, ok := f.links[uuid]; ok && !f.seededDead(u) {
		return u, nil
	}
	return "", ErrNotFound
}

func (f *fakeRepo) ReclaimUsername(_ context.Context, id, squatterUUID, username, dataRef string, expiresAt time.Time) (time.Time, error) {
	if h, ok := f.holds[squatterUUID]; ok {
		return h.expiresAt, nil
	}
	f.blacklist[squatterUUID] = true
	f.holds[squatterUUID] = fakeDataHold{id: id, username: username, dataRef: dataRef, expiresAt: expiresAt}
	return expiresAt, nil
}
func (f *fakeRepo) IsUsernameBlacklisted(_ context.Context, mcUUID string) (bool, error) {
	return f.blacklist[mcUUID], nil
}

func (f *fakeRepo) IsProtectedAdminLink(_ context.Context, mcUUID string) (bool, error) {
	userID, ok := f.links[mcUUID]
	if !ok || f.linkAuthSource[mcUUID] != authSourceThirdParty {
		return false, nil
	}
	for _, u := range f.staff {
		if u.ID == userID && staffRole(u.Role) {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeRepo) ClaimServer(ctx context.Context, n, u string, clearOwner func(context.Context, string) error) (bool, error) {
	if rec, exists := f.byName[n]; exists && rec.Protected {
		return false, nil
	}
	ok, present := f.claimOK[n]
	if !present {
		return false, ErrNotFound
	}
	if ok && f.claimQuotaRefuse[n] {
		return false, ErrQuotaExceeded // mirrors the atomic gate losing the race
	}
	if ok && clearOwner != nil {
		if err := clearOwner(ctx, n); err != nil {
			return false, err
		}
	}
	if ok {
		delete(f.collaborators, n)
	}
	return ok, nil
}
func (f *fakeRepo) AssignPreview(_ context.Context, name, _ string, _ ResourceSpec) (string, []QuotaExcess, error) {
	return f.owners[name].OwnerID, f.assignOver, f.assignErr
}
func (f *fakeRepo) AssignServer(ctx context.Context, name, userID string, res ResourceSpec, allowOver bool, clearOwner func(context.Context, string) error) (string, []QuotaExcess, error) {
	previous, over, err := f.AssignPreview(ctx, name, userID, res)
	switch {
	case err != nil:
		return previous, nil, err
	case len(over) > 0 && !allowOver:
		return previous, over, ErrQuotaExceeded
	}
	if clearOwner != nil {
		if err := clearOwner(ctx, name); err != nil {
			return previous, nil, err
		}
	}
	o := f.owners[name]
	o.OwnerID = userID
	f.owners[name] = o
	if rec, exists := f.byName[name]; exists {
		rec.OwnerID = userID
	}
	delete(f.collaborators, name)
	return previous, over, nil
}
func (f *fakeRepo) RecordJoin(_ context.Context, n, uuid string) error {
	if _, ok := f.byName[n]; !ok {
		return ErrNotFound
	}
	f.joins = append(f.joins, n+":"+uuid)
	return nil
}
func (f *fakeRepo) MyServers(_ context.Context, u string) ([]MyServerView, error) {
	return append([]MyServerView(nil), f.mine[u]...), nil
}
func (f *fakeRepo) ServerOwners(_ context.Context) (map[string]ServerOwnership, error) {
	if f.ownersErr != nil {
		return nil, f.ownersErr
	}
	return f.owners, nil
}
func (f *fakeRepo) ServerTags(_ context.Context) (map[string][]string, error) {
	out := map[string][]string{}
	for name, rec := range f.byName {
		if len(rec.Tags) > 0 {
			out[name] = rec.Tags
		}
	}
	return out, nil
}
func (f *fakeRepo) SetServerTags(_ context.Context, name string, tags []string) error {
	rec, ok := f.byName[name]
	if !ok {
		return ErrNotFound
	}
	rec.Tags = tags
	return nil
}
func (f *fakeRepo) ServerNoticeRecipients(_ context.Context, server string) ([]string, error) {
	return f.noticeTo[server], f.noticeToErr
}
func (f *fakeRepo) SeedServer(_ context.Context, name, subdomain string, _, _, _ int) error {
	if f.seedErr != nil {
		return f.seedErr
	}
	if bound, ok := f.aliases[subdomain]; ok && bound != name {
		return ErrConflict
	}
	for sub, bound := range f.aliases {
		if bound == name && sub != subdomain {
			delete(f.aliases, sub)
		}
	}
	f.seeded[name] = true
	f.aliases[subdomain] = name
	delete(f.collaborators, name)
	if rec, exists := f.byName[name]; exists {
		rec.Protected = false
		rec.OwnerID = ""
		rec.Subdomain = subdomain
	}
	return nil
}
func (f *fakeRepo) Ping(_ context.Context) error { return f.pingErr }
func (f *fakeRepo) Audit(_ context.Context, e AuditEntry) error {
	if f.failAudit != nil {
		return f.failAudit
	}
	f.auditMu.Lock()
	defer f.auditMu.Unlock()
	f.audits = append(f.audits, e)
	if e.Action == "backup.create" || e.Action == "backup.restore" {
		if f.backupRequested == nil {
			f.backupRequested = map[string]time.Time{}
		}
		f.backupRequested[e.ServerName] = time.Now()
	}
	return nil
}

func (f *fakeRepo) ListAudit(_ context.Context, q AuditQuery) ([]AuditRecord, error) {
	f.auditQuery = q
	var out []AuditRecord
	for _, r := range f.auditRows {
		if q.BeforeID == 0 || r.ID < q.BeforeID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (f *fakeRepo) CountAuthFailures(_ context.Context, _ time.Time) (int, error) {
	n := 0
	for _, e := range f.audits {
		if strings.HasPrefix(e.Action, "auth.") && strings.HasSuffix(e.Action, ".failed") {
			n++
		}
	}
	return n, nil
}

func (f *fakeRepo) LastBackupRequest(_ context.Context, serverName string, since time.Time) (time.Time, error) {
	if at, ok := f.backupRequested[serverName]; ok && !at.Before(since) {
		return at, nil
	}
	return time.Time{}, nil
}

func (f *fakeRepo) BackupStoreBytes(context.Context) (int64, error) {
	var n int64
	for _, b := range f.backups {
		if b.view.Status == "present" {
			n += b.view.SizeBytes
		}
	}
	return n, nil
}

func (f *fakeRepo) OwnerBackupStoreBytes(_ context.Context, ownerID string) (int64, int, error) {
	var used int64
	seen := map[string]struct{}{}
	for _, b := range f.backups {
		if b.view.Status == "present" && b.view.FormerOwner != "" {
			seen[b.view.FormerOwner] = struct{}{}
			if b.view.FormerOwner == ownerID {
				used += b.view.SizeBytes
			}
		}
	}
	for _, s := range f.byName {
		if s.OwnerID != "" {
			seen[s.OwnerID] = struct{}{}
		}
	}
	return used, len(seen), nil
}

func (f *fakeRepo) AllBackups(_ context.Context, opts BackupListOpts) ([]BackupView, int, error) {
	return f.pageBackups(opts, func(fakeBackup) bool { return true })
}

func (f *fakeRepo) BackupsForAdmin(_ context.Context, adminUserID string, opts BackupListOpts) ([]BackupView, int, error) {
	return f.pageBackups(opts, func(b fakeBackup) bool {
		rec := f.byName[b.view.ServerName]
		if rec == nil || !rec.Protected {
			return true
		}
		return f.collaborators[rec.Name][adminUserID] != ""
	})
}

func (f *fakeRepo) BackupsForUser(_ context.Context, userID string, opts BackupListOpts) ([]BackupView, int, error) {
	if userID == "" {
		return nil, 0, nil
	}
	return f.pageBackups(opts, func(b fakeBackup) bool {
		rec := f.byName[b.view.ServerName]
		collab := f.collaborators[b.view.ServerName][userID] != ""
		if collab && rec != nil {
			return rec.OwnerID != "" && b.view.FormerOwner == rec.OwnerID
		}
		if b.view.FormerOwner != userID {
			return false
		}
		return rec == nil || !rec.Protected
	})
}

// pageBackups returns present backups newest first and records opts.
func (f *fakeRepo) pageBackups(opts BackupListOpts, allow func(fakeBackup) bool) ([]BackupView, int, error) {
	f.backupListOpts = opts
	var match []BackupView
	for _, b := range f.backups {
		if b.view.Status == "present" && allow(b) &&
			(opts.Server == "" || b.view.ServerName == opts.Server) {
			match = append(match, b.view)
		}
	}
	sort.SliceStable(match, func(i, j int) bool { return match[i].CreatedAt.After(match[j].CreatedAt) })
	lo := min(opts.Offset, len(match))
	hi := min(lo+opts.Limit, len(match))
	return match[lo:hi], len(match), nil
}

func (f *fakeRepo) fakeUserMeta(userID string) (username, email, role string, ok bool) {
	for _, su := range f.seededUsers {
		if su.view.ID == userID {
			return su.view.Username, su.view.Email, su.view.Role, !su.view.Disabled
		}
	}
	for _, u := range f.staff {
		if u.ID == userID && !f.deletedIDs[userID] {
			return u.Username, u.Email, u.Role, true
		}
	}
	return "", "", "", false
}

func (f *fakeRepo) SetServerProtected(_ context.Context, name string, protected bool) error {
	f.collabMu.Lock()
	defer f.collabMu.Unlock()
	rec, ok := f.byName[name]
	if !ok {
		return ErrNotFound
	}
	rec.Protected = protected
	if o, ok := f.owners[name]; ok {
		o.Protected = protected
		f.owners[name] = o
	}
	return nil
}

func (f *fakeRepo) ServerCollaborators(_ context.Context, name string) ([]CollaboratorRecord, error) {
	f.collabMu.RLock()
	defer f.collabMu.RUnlock()
	out := []CollaboratorRecord{}
	for uid, role := range f.collaborators[name] {
		uname, email, urole, ok := f.fakeUserMeta(uid)
		if !ok {
			uname, urole = uid, "user"
		}
		out = append(out, CollaboratorRecord{
			ServerName: name,
			UserID:     uid,
			Username:   uname,
			Email:      email,
			UserRole:   urole,
			Role:       role,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out, nil
}

func (f *fakeRepo) CollaboratorCandidates(_ context.Context, limit int) ([]CollaboratorCandidate, error) {
	if limit <= 0 {
		limit = 100
	}
	seen := map[string]bool{}
	var out []CollaboratorCandidate
	for _, su := range f.seededUsers {
		if su.view.Disabled || su.view.Role == "owner" || seen[su.view.ID] {
			continue
		}
		seen[su.view.ID] = true
		out = append(out, CollaboratorCandidate{
			ID: su.view.ID, Username: su.view.Username, Email: su.view.Email, Role: su.view.Role,
		})
	}
	for _, u := range f.staff {
		if f.deletedIDs[u.ID] || u.Role == "owner" || seen[u.ID] {
			continue
		}
		seen[u.ID] = true
		out = append(out, CollaboratorCandidate{
			ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeRepo) UserCollaboratorRole(_ context.Context, name, userID string) (string, error) {
	f.collabMu.RLock()
	defer f.collabMu.RUnlock()
	if _, ok := f.byName[name]; !ok {
		return "", nil
	}
	return f.collaborators[name][userID], nil
}

func (f *fakeRepo) UserCollaboratorRoles(_ context.Context, userID string) (map[string]string, error) {
	f.collabMu.RLock()
	defer f.collabMu.RUnlock()
	out := map[string]string{}
	for name, users := range f.collaborators {
		if _, ok := f.byName[name]; !ok {
			continue
		}
		if role := users[userID]; role != "" {
			out[name] = role
		}
	}
	return out, nil
}

func (f *fakeRepo) HasAnyCollaboratorAccess(_ context.Context, userID string) (bool, error) {
	f.collabMu.RLock()
	defer f.collabMu.RUnlock()
	for name, users := range f.collaborators {
		if _, ok := f.byName[name]; !ok {
			continue
		}
		if users[userID] != "" {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeRepo) UpsertServerCollaborator(_ context.Context, name, userID, role, grantedBy string) (*CollaboratorRecord, error) {
	f.collabMu.Lock()
	defer f.collabMu.Unlock()
	if _, ok := f.byName[name]; !ok {
		return nil, ErrNotFound
	}
	if f.collaborators[name] == nil {
		f.collaborators[name] = map[string]string{}
	}
	f.collaborators[name][userID] = role
	uname, email, urole, ok := f.fakeUserMeta(userID)
	if !ok {
		uname, urole = userID, "user"
	}
	return &CollaboratorRecord{
		ServerName: name,
		UserID:     userID,
		Username:   uname,
		Email:      email,
		UserRole:   urole,
		Role:       role,
		GrantedBy:  grantedBy,
	}, nil
}

func (f *fakeRepo) DeleteServerCollaborator(_ context.Context, name, userID string) error {
	f.collabMu.Lock()
	defer f.collabMu.Unlock()
	if f.collaborators[name][userID] == "" {
		return ErrNotFound
	}
	delete(f.collaborators[name], userID)
	return nil
}
func (f *fakeRepo) LatestBackup(_ context.Context, serverName string) (*BackupRecord, error) {
	return f.latestBackup(serverName, nil)
}

func (f *fakeRepo) LatestBackupForOwner(_ context.Context, serverName, ownerID string) (*BackupRecord, error) {
	return f.latestBackup(serverName, &ownerID)
}

func (f *fakeRepo) latestBackup(serverName string, ownerID *string) (*BackupRecord, error) {
	var latest *fakeBackup
	for i := range f.backups {
		b := &f.backups[i]
		if b.view.Status != "present" || b.view.ServerName != serverName || b.view.Corrupt {
			continue
		}
		if ownerID != nil && b.view.FormerOwner != *ownerID {
			continue
		}
		if latest == nil || b.view.CreatedAt.After(latest.view.CreatedAt) {
			latest = b
		}
	}
	if latest == nil {
		return nil, ErrNotFound
	}
	return &BackupRecord{
		ID: latest.view.ID, ServerName: latest.view.ServerName,
		FormerOwner: latest.view.FormerOwner, BackupRef: latest.ref,
		SizeBytes: latest.view.SizeBytes, SHA256: latest.sha256, CreatedAt: latest.view.CreatedAt,
	}, nil
}

func (f *fakeRepo) BackupByID(_ context.Context, id string) (*BackupRecord, error) {
	for i := range f.backups {
		b := &f.backups[i]
		if b.view.Status == "present" && b.view.ID == id {
			return &BackupRecord{
				ID: b.view.ID, ServerName: b.view.ServerName,
				FormerOwner: b.view.FormerOwner, BackupRef: b.ref,
				SizeBytes: b.view.SizeBytes, Corrupt: b.view.Corrupt, SHA256: b.sha256,
			}, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeRepo) ExpireBackup(_ context.Context, id string, at time.Time) error {
	for i := range f.backups {
		b := &f.backups[i]
		if b.view.Status == "present" && b.view.ID == id {
			b.view.Status = "expired"
			if at.Before(b.view.ExpiresAt) {
				b.view.ExpiresAt = at
			}
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeRepo) UserByUsername(_ context.Context, username string) (*StaffUser, error) {
	if u, ok := f.staff[username]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrNotFound
}
func (f *fakeRepo) UserByID(_ context.Context, id string) (*StaffUser, error) {
	for _, u := range f.staff {
		if u.ID == id {
			cp := *u
			return &cp, nil
		}
	}
	return nil, ErrNotFound
}
func (f *fakeRepo) UpsertOwner(_ context.Context, id, username, email string) error {
	// Preserves the existing id so live sessions survive a re-bootstrap.
	if existing, ok := f.staff[username]; ok {
		id = existing.ID
	}
	f.staff[username] = &StaffUser{
		ID: id, Username: username, Email: email, Role: "admin",
	}
	return nil
}
func (f *fakeRepo) AdminExists(_ context.Context) (bool, error) {
	if f.failAdminExists != nil {
		return false, f.failAdminExists
	}
	for _, u := range f.staff {
		if u.Role == "admin" || u.Role == "owner" {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeRepo) CreateSession(_ context.Context, ns NewSession) error {
	f.sessions[ns.TokenHash] = &fakeSession{
		userID: ns.UserID, expiresAt: ns.ExpiresAt, createdAt: ns.CreatedAt, lastSeen: ns.CreatedAt,
		userAgent: ns.UserAgent, clientIP: ns.ClientIP, reauthAt: ns.ReauthAt,
	}
	return nil
}
func (f *fakeRepo) MarkSessionReauth(_ context.Context, tokenHash string, at time.Time) error {
	if f.failMarkReauth != nil {
		return f.failMarkReauth
	}
	if s, ok := f.sessions[tokenHash]; ok && !s.revoked {
		s.reauthAt = at
	}
	return nil
}

type fakeAPIToken struct {
	APIToken
	hash    string
	revoked bool
}

func (t *fakeAPIToken) live(now time.Time) bool {
	return !t.revoked && (t.ExpiresAt == nil || t.ExpiresAt.After(now))
}

func (f *fakeRepo) CreateAPIToken(_ context.Context, t *APIToken, hash string, limit int, now time.Time) error {
	n := 0
	for i := range f.apiTokens {
		if f.apiTokens[i].UserID == t.UserID && f.apiTokens[i].live(now) {
			n++
		}
	}
	if n >= limit {
		return ErrAPITokenLimit
	}
	t.CreatedAt = now
	f.apiTokens = append(f.apiTokens, fakeAPIToken{APIToken: *t, hash: hash})
	return nil
}

func (f *fakeRepo) ListAPITokens(_ context.Context, userID string, now time.Time) ([]APIToken, error) {
	var out []APIToken
	for i := len(f.apiTokens) - 1; i >= 0; i-- {
		if t := f.apiTokens[i]; t.UserID == userID && t.live(now) {
			out = append(out, t.APIToken)
		}
	}
	return out, nil
}

func (f *fakeRepo) RevokeAPIToken(_ context.Context, userID, id string, _ time.Time) error {
	for i := range f.apiTokens {
		if t := &f.apiTokens[i]; t.ID == id && t.UserID == userID && !t.revoked {
			t.revoked = true
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeRepo) RevokeAllUserAPITokens(_ context.Context, userID string, _ time.Time) error {
	for i := range f.apiTokens {
		if f.apiTokens[i].UserID == userID && !f.apiTokens[i].revoked {
			f.apiTokens[i].revoked = true
		}
	}
	return nil
}

func (f *fakeRepo) APITokenUser(_ context.Context, hash string, now time.Time) (*StaffUser, *APIToken, error) {
	for i := range f.apiTokens {
		t := &f.apiTokens[i]
		if t.hash != hash || !t.live(now) {
			continue
		}
		for _, u := range f.staff {
			if u.ID == t.UserID && !f.seededDead(u.ID) {
				su, tok := *u, t.APIToken
				return &su, &tok, nil
			}
		}
	}
	return nil, nil, ErrNotFound
}

func (f *fakeRepo) TouchAPIToken(_ context.Context, id string, now time.Time) error {
	for i := range f.apiTokens {
		if f.apiTokens[i].ID == id {
			f.apiTokens[i].LastUsedAt = ptrTime(now)
		}
	}
	return nil
}

func (f *fakeRepo) liveSession(s *fakeSession, now time.Time) (*StaffUser, bool) {
	if s.revoked || !s.expiresAt.After(now) {
		return nil, false
	}
	for _, u := range f.staff {
		if u.ID != s.userID {
			continue
		}
		if f.seededDead(u.ID) {
			return nil, false
		}
		if u.Role != "user" && !s.lastSeenAt(now).After(now.Add(-staffSessionIdle)) {
			return nil, false
		}
		return u, true
	}
	return nil, false
}

func (s *fakeSession) lastSeenAt(now time.Time) time.Time {
	if s.lastSeen.IsZero() {
		return now
	}
	return s.lastSeen
}

func (f *fakeRepo) SessionUser(_ context.Context, tokenHash string, now time.Time) (*SessionedUser, error) {
	if f.failSessionUser != nil {
		return nil, f.failSessionUser
	}
	s, ok := f.sessions[tokenHash]
	if !ok {
		return nil, ErrNotFound
	}
	u, ok := f.liveSession(s, now)
	if !ok {
		return nil, ErrNotFound
	}
	return &SessionedUser{
		ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role,
		EmailVerified: u.EmailVerified, LastSeenAt: s.lastSeenAt(now), ReauthAt: s.reauthAt,
	}, nil
}
func (f *fakeRepo) TouchSession(_ context.Context, tokenHash string, now time.Time) error {
	if f.failTouchSession != nil {
		return f.failTouchSession
	}
	if s, ok := f.sessions[tokenHash]; ok && s.lastSeen.Before(now) {
		s.lastSeen = now
		s.touches++
	}
	return nil
}
func (f *fakeRepo) RevokeSession(_ context.Context, tokenHash string) error {
	if s, ok := f.sessions[tokenHash]; ok {
		s.revoked = true
	}
	return nil
}
func (f *fakeRepo) RevokeUserSession(_ context.Context, userID, tokenHash string) error {
	s, ok := f.sessions[tokenHash]
	if !ok || s.userID != userID || s.revoked {
		return ErrNotFound
	}
	s.revoked = true
	return nil
}
func (f *fakeRepo) RevokeOtherUserSessions(_ context.Context, userID, keepTokenHash string) (int, error) {
	if f.failRevokeOthers != nil {
		return 0, f.failRevokeOthers
	}
	n := 0
	for hash, s := range f.sessions {
		if s.userID == userID && hash != keepTokenHash && !s.revoked {
			s.revoked = true
			n++
		}
	}
	return n, nil
}
func (f *fakeRepo) GetSetting(_ context.Context, key string) ([]byte, error) {
	if f.failGetSetting != nil {
		return nil, f.failGetSetting
	}
	if v, ok := f.settings[key]; ok {
		return v, nil
	}
	return nil, ErrNotFound
}
func (f *fakeRepo) SetSetting(_ context.Context, key string, value []byte) error {
	f.settings[key] = value
	return nil
}

func (f *fakeRepo) CompareAndSetSetting(ctx context.Context, key string, expected, value []byte) error {
	current, exists := f.settings[key]
	if (expected == nil && exists) || (expected != nil && (!exists || string(current) != string(expected))) {
		return ErrConflict
	}
	return f.SetSetting(ctx, key, value)
}

type seededUser struct {
	view   UserView
	detail UserDetail
}

func (f *fakeRepo) seedUser(u UserView) {
	su := &StaffUser{ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role}
	f.staff[u.Username] = su
	f.seededUsers = append(f.seededUsers, seededUser{view: u, detail: UserDetail{UserView: u}})
}

func (f *fakeRepo) ListUsers(_ context.Context, opts ListUsersOpts) ([]UserView, int, error) {
	var filtered []UserView
	for _, su := range f.seededUsers {
		u := su.view
		if opts.Query != "" {
			q := strings.ToLower(opts.Query)
			ul := strings.ToLower(u.Username)
			el := strings.ToLower(u.Email)
			if !strings.Contains(ul, q) && !strings.Contains(el, q) {
				continue
			}
		}
		if opts.Role != "" && u.Role != opts.Role {
			continue
		}
		switch opts.Hidden {
		case "true":
			if !u.Disabled {
				continue
			}
		case "false":
			if u.Disabled {
				continue
			}
		}
		filtered = append(filtered, u)
	}
	total := len(filtered)
	limit := opts.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	if offset >= len(filtered) {
		return []UserView{}, total, nil
	}
	end := offset + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
		filtered[i], filtered[j] = filtered[j], filtered[i]
	}
	return filtered[offset:end], total, nil
}

func (f *fakeRepo) UserDetail(_ context.Context, userID string) (*UserDetail, error) {
	if f.failUserDetail != nil {
		return nil, f.failUserDetail
	}
	deletedAt := time.Unix(1_700_000_000, 0)
	for _, su := range f.seededUsers {
		if su.view.ID == userID {
			return &su.detail, nil
		}
	}
	// Fixtures seeded only in f.staff remain live for detail reads.
	for _, u := range f.staff {
		if u.ID == userID {
			if f.deletedIDs[userID] {
				return &UserDetail{UserView: UserView{
					ID: u.ID, Username: u.Username, Role: u.Role, Disabled: true,
				}, DeletedAt: &deletedAt}, nil
			}
			return &UserDetail{UserView: UserView{
				ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role,
			}}, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeRepo) CreateUser(_ context.Context, input CreateUserInput, _ string) (*UserView, error) {
	for _, su := range f.seededUsers {
		if su.view.Username == input.Username {
			return nil, ErrConflict
		}
	}
	id := "test-" + input.Username
	u := UserView{
		ID: id, Username: input.Username, Email: input.Email,
		Role:      input.Role,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	d := UserDetail{UserView: u}
	f.seededUsers = append(f.seededUsers, seededUser{view: u, detail: d})
	f.staff[input.Username] = &StaffUser{ID: u.ID, Username: u.Username, Email: u.Email, Role: u.Role}
	return &u, nil
}

func (f *fakeRepo) UpdateUser(_ context.Context, userID string, patch UpdateUserInput, _ string) (*UserView, error) {
	for i, su := range f.seededUsers {
		if su.view.ID != userID {
			continue
		}
		if patch.Username != nil {
			for _, other := range f.seededUsers {
				if other.view.ID != userID && other.view.Username == *patch.Username {
					return nil, ErrConflict
				}
			}
			f.seededUsers[i].view.Username = *patch.Username
			f.seededUsers[i].detail.Username = *patch.Username
		}
		if patch.Email != nil {
			// Changing the address voids its verification.
			if *patch.Email != f.seededUsers[i].view.Email {
				f.seededUsers[i].view.EmailVerified = false
				f.seededUsers[i].detail.EmailVerified = false
			}
			f.seededUsers[i].view.Email = *patch.Email
			f.seededUsers[i].detail.Email = *patch.Email
		}
		if patch.Role != nil {
			prevRole := f.seededUsers[i].view.Role
			f.seededUsers[i].view.Role = *patch.Role
			f.seededUsers[i].detail.Role = *patch.Role
			for _, st := range f.staff {
				if st.ID == userID {
					st.Role = *patch.Role
				}
			}
			if *patch.Role != prevRole {
				for _, s := range f.sessions {
					if s.userID == userID {
						s.revoked = true
					}
				}
				for j := range f.apiTokens {
					if f.apiTokens[j].UserID == userID {
						f.apiTokens[j].revoked = true
					}
				}
				f.deviceMu.Lock()
				f.revokeTrustedDevicesLocked(userID, "")
				f.deviceMu.Unlock()
				if !isOwnerRole(*patch.Role) {
					delete(f.ownerPasswords, userID)
				}
			}
		}
		v := f.seededUsers[i].view
		return &v, nil
	}
	return nil, ErrNotFound
}

func (f *fakeRepo) DeleteUser(ctx context.Context, userID, _ string, clearPorts func(context.Context, string) error) error {
	for i, su := range f.seededUsers {
		if su.view.ID == userID {
			for name, record := range f.byName {
				if record.OwnerID == userID {
					if err := clearPorts(ctx, name); err != nil {
						return err
					}
				}
			}
			now := time.Now()
			for _, record := range f.byName {
				if record.OwnerID == userID && record.Retire == nil {
					record.Retire = &RetireState{RequestedAt: now}
				}
			}
			f.seededUsers = append(f.seededUsers[:i], f.seededUsers[i+1:]...)
			f.deletedIDs[userID] = true
			// Deletion severs the login credential and MC-UUID claim.
			for uuid, uid := range f.links {
				if uid == userID {
					delete(f.links, uuid)
					delete(f.linkAuthSource, uuid)
				}
			}
			for cid, cred := range f.passkeyCreds {
				if cred.UserID == userID {
					delete(f.passkeyCreds, cid)
				}
			}
			for _, users := range f.collaborators {
				delete(users, userID)
			}
			f.deviceMu.Lock()
			f.revokeTrustedDevicesLocked(userID, "")
			f.deviceMu.Unlock()
			return nil
		}
	}
	return ErrNotFound
}

func (f *fakeRepo) PatchServerPorts(_ context.Context, name, ownerID string, apply func() error) error {
	record, ok := f.byName[name]
	if !ok {
		return ErrNotFound
	}
	if ownerID != "" {
		isManager := f.collaborators[name][ownerID] == CollabRoleManager
		if (!isManager && (record.Protected || record.OwnerID != ownerID)) || f.deletedIDs[ownerID] {
			return errForbidden
		}
		if record.Retire != nil {
			return errServerRetiring
		}
	}
	return apply()
}

func (f *fakeRepo) SetUserDisabled(_ context.Context, userID string, disabled bool) error {
	for i, su := range f.seededUsers {
		if su.view.ID == userID {
			f.seededUsers[i].view.Disabled = disabled
			f.seededUsers[i].detail.Disabled = disabled
			if disabled {
				f.deviceMu.Lock()
				f.revokeTrustedDevicesLocked(userID, "")
				f.deviceMu.Unlock()
			}
			return nil
		}
	}
	return ErrNotFound
}

// fakeMigration mirrors an account_migrations row; zero times mean the NULL column.
type fakeMigration struct {
	id             string
	sourceUserID   string
	targetUserID   string
	state          string
	confirmFactor  string
	confirmSession string
	confirmedAt    time.Time
	codeHash       string
	codeExpiresAt  time.Time
	redeemedAt     time.Time
	createdAt      time.Time
}

func (m *fakeMigration) view() *MigrationView {
	v := &MigrationView{
		ID: m.id, SourceUserID: m.sourceUserID, TargetUserID: m.targetUserID,
		State: m.state, ConfirmFactor: m.confirmFactor, ConfirmSession: m.confirmSession,
		CreatedAt: m.createdAt,
	}
	if !m.confirmedAt.IsZero() {
		t := m.confirmedAt
		v.ConfirmedAt = &t
	}
	if !m.codeExpiresAt.IsZero() {
		t := m.codeExpiresAt
		v.CodeExpiresAt = &t
	}
	return v
}

func (f *fakeRepo) userLive(userID string) bool {
	for _, su := range f.seededUsers {
		if su.view.ID == userID {
			return su.detail.DeletedAt == nil
		}
	}
	return false
}

func (f *fakeRepo) StartMigration(_ context.Context, id, sourceUserID string, now time.Time) error {
	if !f.userLive(sourceUserID) {
		return ErrNotFound
	}
	for k, m := range f.migrations { // supersede any prior non-redeemed row for the source
		if m.sourceUserID == sourceUserID && m.state != "redeemed" {
			delete(f.migrations, k)
		}
	}
	f.migrations[id] = &fakeMigration{
		id: id, sourceUserID: sourceUserID, state: "initiated", createdAt: now,
	}
	return nil
}

func (f *fakeRepo) MigrationForSource(_ context.Context, sourceUserID string) (*MigrationView, error) {
	for _, m := range f.migrations {
		if m.sourceUserID == sourceUserID && m.state != "redeemed" {
			return m.view(), nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeRepo) ConfirmMigration(_ context.Context, sourceUserID, factor, session string, now time.Time) error {
	for _, m := range f.migrations {
		if m.sourceUserID != sourceUserID {
			continue
		}
		lapsed := m.state == "confirmed" && (m.confirmSession != session || !m.confirmedAt.After(now.Add(-migrateConfirmWindow)))
		expired := m.state == "code_issued" && !m.codeExpiresAt.After(now)
		if m.state == "initiated" || lapsed || expired {
			m.state = "confirmed"
			m.confirmFactor = factor
			m.confirmSession = session
			m.confirmedAt = now
			m.targetUserID, m.codeHash, m.codeExpiresAt = "", "", time.Time{}
			return nil
		}
	}
	return ErrConflict
}

func (f *fakeRepo) IssueMigrationCode(_ context.Context, sourceUserID, targetUserID, session, codeHash string, now, expiresAt time.Time) error {
	for _, m := range f.migrations {
		if m.sourceUserID == sourceUserID && m.state == "confirmed" &&
			m.confirmSession == session && m.confirmedAt.After(now.Add(-migrateConfirmWindow)) {
			m.state = "code_issued"
			m.targetUserID = targetUserID
			m.codeHash = codeHash
			m.codeExpiresAt = expiresAt
			return nil
		}
	}
	return ErrConflict
}

func (f *fakeRepo) RedeemMigration(_ context.Context, targetUserID, codeHash string, now time.Time) (string, []string, error) {
	var mig *fakeMigration
	for _, m := range f.migrations {
		if m.codeHash == codeHash && m.targetUserID == targetUserID &&
			m.state == "code_issued" && m.codeExpiresAt.After(now) {
			mig = m
			break
		}
	}
	if mig == nil {
		return "", nil, ErrLinkCodeInvalid
	}
	if f.migrateQuotaRefuse[targetUserID] {
		for _, rec := range f.byName {
			if rec.OwnerID == mig.sourceUserID {
				return "", nil, ErrQuotaExceeded // before anything moves, as the real gate
			}
		}
	}
	var moved []string
	for name, rec := range f.byName {
		if rec.OwnerID == mig.sourceUserID {
			rec.OwnerID = targetUserID
			moved = append(moved, name)
		}
	}
	sort.Strings(moved) // deterministic for assertions
	for i, su := range f.seededUsers {
		if su.view.ID == mig.sourceUserID {
			f.seededUsers[i].view.Disabled = true
			f.seededUsers[i].detail.Disabled = true
			t := now
			f.seededUsers[i].detail.DeletedAt = &t
		}
	}
	mig.state = "redeemed"
	mig.redeemedAt = now
	return mig.sourceUserID, moved, nil
}

func (f *fakeRepo) liveUserExists(id string) bool {
	for _, su := range f.seededUsers {
		if su.view.ID == id && su.detail.DeletedAt == nil {
			return true
		}
	}
	return false
}

// seededDead treats unseeded fixtures as live.
func (f *fakeRepo) seededDead(id string) bool {
	if f.deletedIDs[id] {
		return true
	}
	for _, su := range f.seededUsers {
		if su.view.ID == id {
			return su.view.Disabled || su.detail.DeletedAt != nil
		}
	}
	return false
}

// seededDeleted excludes disabled accounts because they still retain their identity.
func (f *fakeRepo) seededDeleted(id string) bool {
	if f.deletedIDs[id] {
		return true
	}
	for _, su := range f.seededUsers {
		if su.view.ID == id {
			return su.detail.DeletedAt != nil
		}
	}
	return false
}

func (f *fakeRepo) GetQuotas(_ context.Context, userID string) (*QuotaView, error) {
	if !f.liveUserExists(userID) {
		return nil, ErrNotFound
	}
	v := &QuotaView{UserID: userID}
	if f.fakeQuotas == nil {
		return v, nil
	}
	if qv, ok := f.fakeQuotas[userID]; ok {
		v.Custom = true
		v.MaxServers = qv.MaxServers
		v.MaxCPUMilli = qv.MaxCPUMilli
		v.MaxMemoryMB = qv.MaxMemoryMB
		v.MaxStorageGB = qv.MaxStorageGB
	}
	return v, nil
}

func (f *fakeRepo) ClearQuotas(_ context.Context, userID string) (*QuotaView, error) {
	if !f.liveUserExists(userID) {
		return nil, ErrNotFound
	}
	delete(f.fakeQuotas, userID)
	return &QuotaView{UserID: userID}, nil
}

func (f *fakeRepo) SetQuotas(_ context.Context, userID string, qi QuotaInput, _ string) (*QuotaView, error) {
	if !f.liveUserExists(userID) {
		return nil, ErrNotFound
	}
	if f.fakeQuotas == nil {
		f.fakeQuotas = map[string]*QuotaView{}
	}
	f.fakeQuotas[userID] = &QuotaView{UserID: userID, Custom: true, MaxServers: qi.MaxServers,
		MaxCPUMilli: qi.MaxCPUMilli, MaxMemoryMB: qi.MaxMemoryMB, MaxStorageGB: qi.MaxStorageGB}
	return f.fakeQuotas[userID], nil
}

func (f *fakeRepo) ListUserSessions(_ context.Context, userID string, now time.Time) ([]SessionView, error) {
	var out []SessionView
	for hash, s := range f.sessions {
		if _, live := f.liveSession(s, now); live && s.userID == userID {
			out = append(out, SessionView{
				TokenHash: hash, CreatedAt: s.createdAt, ExpiresAt: s.expiresAt,
				LastSeenAt: s.lastSeenAt(now), UserAgent: s.userAgent, ClientIP: s.clientIP,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeenAt.After(out[j].LastSeenAt) })
	return out, nil
}

func (f *fakeRepo) RevokeAllUserSessions(_ context.Context, userID string) error {
	for _, s := range f.sessions {
		if s.userID == userID {
			s.revoked = true
		}
	}
	f.deviceMu.Lock()
	f.revokeTrustedDevicesLocked(userID, "")
	f.deviceMu.Unlock()
	return nil
}

func (f *fakeRepo) ListUserLinks(_ context.Context, userID string) ([]LinkedAccount, error) {
	out := []LinkedAccount{}
	for mcUUID, uid := range f.links {
		if uid != userID {
			continue
		}
		src := f.linkAuthSource[mcUUID]
		if src == "" {
			src = authSourceMojang
		}
		out = append(out, LinkedAccount{MCUUID: mcUUID, AuthSource: src, VerifiedAt: time.Now().UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MCUUID < out[j].MCUUID })
	return out, nil
}

func (f *fakeRepo) UnlinkOwnAccount(_ context.Context, userID, mcUUID string) error {
	if f.links[mcUUID] != userID {
		return ErrNotFound
	}
	totalLinks := 0
	for _, uid := range f.links {
		if uid == userID {
			totalLinks++
		}
	}
	role := "user"
	emailVerified := false
	for _, u := range f.staff {
		if u.ID == userID {
			role = u.Role
			emailVerified = u.EmailVerified
		}
	}
	if role == "user" && totalLinks == 1 && !emailVerified {
		passkeys := 0
		for _, c := range f.passkeyCreds {
			if c.UserID == userID {
				passkeys++
			}
		}
		if passkeys == 0 {
			return ErrLastLoginMethod
		}
	}
	delete(f.links, mcUUID)
	delete(f.linkAuthSource, mcUUID)
	if totalLinks == 1 {
		delete(f.linked, userID)
	}
	if u, ok := f.staff[mcUUID]; ok && u.ID == userID {
		delete(f.staff, mcUUID)
		u.Username = "unlinked-" + u.ID
		f.staff[u.Username] = u
	}
	return nil
}

func (f *fakeRepo) UnlinkAccount(_ context.Context, userID, mcUUID string) error {
	if f.links[mcUUID] != userID {
		return ErrNotFound
	}
	delete(f.links, mcUUID)
	delete(f.linkAuthSource, mcUUID)
	if u, ok := f.staff[mcUUID]; ok && u.ID == userID {
		delete(f.staff, mcUUID)
		u.Username = "unlinked-" + u.ID
		f.staff[u.Username] = u
	}
	return nil
}

func (f *fakeRepo) LinkAccount(_ context.Context, userID, mcUUID, authSource string) error {
	if !f.liveUserExists(userID) {
		return ErrNotFound
	}
	if existing, ok := f.links[mcUUID]; ok && existing != userID {
		return ErrConflict
	}
	f.links[mcUUID] = userID
	f.linkAuthSource[mcUUID] = authSource
	f.linked[userID] = true
	return nil
}

func (f *fakeRepo) UserByEmail(_ context.Context, email string) (*StaffUser, error) {
	for _, u := range f.staff {
		if u.EmailVerified && strings.EqualFold(u.Email, email) && !f.seededDead(u.ID) {
			su := *u
			return &su, nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeRepo) ConsumeLoginEmailOTP(_ context.Context, userID, purpose, codeHash string, now time.Time) error {
	var live, open []*fakeEmailOTP
	matched := false
	for _, o := range f.otps {
		if o.userID != userID || o.purpose != purpose || o.consumed || !o.expiresAt.After(now) {
			continue
		}
		live = append(live, o)
		if o.attempts < otpMaxAttempts {
			open = append(open, o)
			matched = matched || o.codeHash == codeHash
		}
	}
	if len(live) == 0 {
		return ErrOTPInvalid
	}
	if until, _ := f.OTPLockedUntil(context.Background(), userID, purpose, now); !until.IsZero() {
		return &OTPAccountLockedError{Until: until}
	}
	if len(open) == 0 {
		return ErrOTPLocked
	}
	if !matched {
		return f.chargeOTP(open, userID, purpose, now) // a typo costs an attempt but consumes nothing
	}
	for _, o := range live {
		o.consumed = true
	}
	return nil
}

func (f *fakeRepo) CreateOpLoginRequest(_ context.Context, req NewOpLoginRequest) error {
	f.opLogins[req.ID] = &fakeOpLogin{
		id: req.ID, userID: req.UserID, email: req.Email, status: "pending",
		expiresAt: req.ExpiresAt, createdAt: req.ExpiresAt, // createdAt proxy: constant TTL ⇒ later expiry == later creation
		clientIP: req.ClientIP, userAgent: req.UserAgent,
	}
	return nil
}

func (f *fakeRepo) OpLoginRequestByID(_ context.Context, id string) (*OpLoginRequest, error) {
	r, ok := f.opLogins[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &OpLoginRequest{
		ID: r.id, UserID: r.userID, Username: f.usernameFor(r.userID), Email: r.email,
		ExpiresAt: r.expiresAt, CreatedAt: r.createdAt, Status: r.status, Consumed: r.consumed,
		ClientIP: r.clientIP, UserAgent: r.userAgent,
	}, nil
}

// ConsumeOpLoginRequest refuses a pending request itself, independent of the handler's approval read.
func (f *fakeRepo) ConsumeOpLoginRequest(_ context.Context, id string, now time.Time) error {
	r, ok := f.opLogins[id]
	if !ok || r.status != "approved" || r.consumed || !r.expiresAt.After(now) {
		return ErrNotFound
	}
	r.consumed = true
	return nil
}

// ListPendingOpLogins returns live (pending, unconsumed, unexpired) requests oldest first.
func (f *fakeRepo) ListPendingOpLogins(_ context.Context, now time.Time) ([]OpLoginRequest, error) {
	var out []OpLoginRequest
	for _, r := range f.opLogins {
		if r.consumed || r.status != "pending" || !r.expiresAt.After(now) {
			continue
		}
		out = append(out, OpLoginRequest{
			ID: r.id, UserID: r.userID, Username: f.usernameFor(r.userID),
			Email: r.email, ExpiresAt: r.expiresAt, Status: "pending", CreatedAt: r.createdAt,
			ClientIP: r.clientIP, UserAgent: r.userAgent,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (f *fakeRepo) ApproveOpLogin(_ context.Context, id, approverUserID string, now time.Time) error {
	r, ok := f.opLogins[id]
	if !ok || r.consumed || r.status != "pending" || !r.expiresAt.After(now) {
		return ErrNotFound
	}
	r.status = "approved"
	return nil
}

// RedeemSetupToken returns ErrNotFound for an absent, spent or expired token; failRedeemSetup fails it outright.
func (f *fakeRepo) RedeemSetupToken(ctx context.Context, tokenHash string, now time.Time, s NewSession) (string, error) {
	if f.failRedeemSetup != nil {
		return "", f.failRedeemSetup
	}
	tok, ok := f.setupTokens[tokenHash]
	if !ok || !tok.ConsumedAt.IsZero() || !tok.ExpiresAt.After(now) {
		return "", ErrNotFound
	}
	tok.ConsumedAt = now
	f.setupTokens[tokenHash] = tok
	s.UserID = tok.UserID
	if err := f.CreateSession(ctx, s); err != nil {
		return "", err
	}
	return tok.UserID, nil
}

func (f *fakeRepo) usernameFor(userID string) string {
	for _, u := range f.staff {
		if u.ID == userID {
			return u.Username
		}
	}
	return ""
}

type fakeRestorer struct {
	err       error
	calls     int
	gotName   string
	gotRef    string
	gotSHA256 string
}

func (f *fakeRestorer) Restore(_ context.Context, name, ref, sha256 string) error {
	f.calls++
	f.gotName, f.gotRef, f.gotSHA256 = name, ref, sha256
	return f.err
}

type fakeCluster struct {
	byName        map[string]*ServerInfo
	bySub         map[string]*ServerInfo
	list          []ServerInfo
	listErr       error
	desired       map[string]v1alpha1.DesiredState
	created       map[string]CreateServerInput
	patched       map[string]ServerSpecPatch
	startupSpecs  map[string]v1alpha1.MinecraftServerSpec
	startupReads  []string
	clearedPorts  []string
	clearPortsErr error
	noWorld       map[string]bool
	ensured       []string
	orphanWorld   map[string]bool // names with a world volume but no server
	createErr     error
	pingErr       error
	patchErr      error
	goneOnPatch   bool             // PatchServerSpec finds the server deleted since it was read
	maintErr      map[string]error // AcquireMaintenance result per server
	fileAccessErr error
	wakeErr       map[string]error
	acquired      []string // "name:kind" per admitted AcquireMaintenance
	released      []string
	retried       []string
	killed        []string
	feeds         []ServerEventFeed
	mailed        map[string]int64 // MarkEventsMailed: name -> seq
}

func newFakeCluster() *fakeCluster {
	return &fakeCluster{byName: map[string]*ServerInfo{}, bySub: map[string]*ServerInfo{},
		desired: map[string]v1alpha1.DesiredState{}, created: map[string]CreateServerInput{},
		patched: map[string]ServerSpecPatch{}, startupSpecs: map[string]v1alpha1.MinecraftServerSpec{}, noWorld: map[string]bool{},
		maintErr: map[string]error{}, wakeErr: map[string]error{}}
}
func (c *fakeCluster) GetServer(_ context.Context, n string) (*ServerInfo, error) {
	if s, ok := c.byName[n]; ok {
		if s.UID == "" {
			cp := *s
			cp.UID = "uid-" + n
			return &cp, nil
		}
		return s, nil
	}
	return nil, ErrNotFound
}
func (c *fakeCluster) GetStartupSettings(_ context.Context, n string) (*ServerStartupSettings, error) {
	c.startupReads = append(c.startupReads, n)
	if _, ok := c.byName[n]; !ok {
		return nil, ErrNotFound
	}
	spec := c.startupSpecs[n]
	return serverStartupSettings(&spec), nil
}
func (c *fakeCluster) GetBySubdomain(_ context.Context, s string) (*ServerInfo, error) {
	if v, ok := c.bySub[s]; ok {
		return v, nil
	}
	return nil, ErrNotFound
}
func (c *fakeCluster) ListServers(_ context.Context) ([]ServerInfo, error) {
	if c.listErr != nil {
		return nil, c.listErr
	}
	return c.list, nil
}
func (c *fakeCluster) Ping(_ context.Context) error { return c.pingErr }

func (c *fakeCluster) ServerEventFeeds(context.Context) ([]ServerEventFeed, error) {
	out := slices.Clone(c.feeds)
	for i := range out {
		if seq, ok := c.mailed[out[i].Name]; ok {
			out[i].Mailed = seq
		}
	}
	return out, nil
}
func (c *fakeCluster) MarkEventsMailed(_ context.Context, name string, seq int64) error {
	if c.mailed == nil {
		c.mailed = map[string]int64{}
	}
	c.mailed[name] = seq
	return nil
}

func (c *fakeCluster) WorldVolumeExists(_ context.Context, n string) (bool, error) {
	if c.orphanWorld[n] {
		return true, nil
	}
	_, known := c.byName[n]
	return known && !c.noWorld[n], nil
}

func (c *fakeCluster) EnsureWorldVolume(_ context.Context, n string) error {
	if _, known := c.byName[n]; !known {
		return ErrNotFound
	}
	delete(c.noWorld, n)
	c.ensured = append(c.ensured, n)
	return nil
}

func (c *fakeCluster) EnsureSystemLobby(ctx context.Context, image string) error {
	if s, ok := c.byName[naming.SystemLobbyServer]; ok {
		if s.Phase == string(v1alpha1.PhaseFailed) && s.DesiredState == string(v1alpha1.DesiredRunning) {
			return c.RetryStart(ctx, naming.SystemLobbyServer)
		}
		return c.SetDesiredState(ctx, naming.SystemLobbyServer, v1alpha1.DesiredRunning)
	}
	if image == "" {
		return ErrNotFound
	}
	if err := c.wakeErr[naming.SystemLobbyServer]; err != nil {
		return err
	}
	c.byName[naming.SystemLobbyServer] = &ServerInfo{
		Name:         naming.SystemLobbyServer,
		Subdomain:    naming.SystemLobbyServer,
		Image:        image,
		DesiredState: string(v1alpha1.DesiredRunning),
		ReaperExempt: true,
	}
	c.desired[naming.SystemLobbyServer] = v1alpha1.DesiredRunning
	return nil
}

func (c *fakeCluster) SetDesiredState(_ context.Context, n string, s v1alpha1.DesiredState) error {
	if _, ok := c.byName[n]; !ok {
		return ErrNotFound
	}
	if err := c.wakeErr[n]; err != nil && s == v1alpha1.DesiredRunning {
		return err
	}
	c.desired[n] = s
	return nil
}

func (c *fakeCluster) RetryStart(ctx context.Context, n string) error {
	if err := c.SetDesiredState(ctx, n, v1alpha1.DesiredRunning); err != nil {
		return err
	}
	c.retried = append(c.retried, n)
	return nil
}
func (c *fakeCluster) RestartServer(ctx context.Context, n string) error {
	return c.RetryStart(ctx, n)
}

func (c *fakeCluster) KillServer(ctx context.Context, n string) error {
	if err := c.SetDesiredState(ctx, n, v1alpha1.DesiredStopped); err != nil {
		return err
	}
	c.killed = append(c.killed, n)
	return nil
}

func (c *fakeCluster) CheckFileAccess(context.Context, string) error {
	return c.fileAccessErr
}

func TestRestartAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, server, role, user string
		staff                    bool
		status                   int
	}{
		{"owner of player server", "survival", "user", "owner1", false, 202},
		{"other player", "survival", "user", "stranger", false, 403},
		{"Owner console system service", "lobby", "owner", "owner1", true, 202},
		{"player system service", "lobby", "user", "owner1", false, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, cl, _ := mkFiles(t)
			cl.byName[tc.server] = &ServerInfo{Name: tc.server, Phase: "Running", DesiredState: "Running", Ready: true}
			a.External = staticExternal{p: &Principal{UserID: tc.user, Role: tc.role, ViaAdminAccess: tc.staff}}
			w := do(a.ExternalHandler(), "POST", "/api/v1/servers/"+tc.server+"/restart", "", nil)
			if w.Code != tc.status {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.status, w.Body.String())
			}
			if (len(cl.retried) == 1) != (tc.status == 202) {
				t.Fatalf("unauthorized restart or missing request: %v", cl.retried)
			}
		})
	}
}

func (c *fakeCluster) AcquireMaintenance(_ context.Context, n, kind string) error {
	if err := c.maintErr[n]; err != nil {
		return err
	}
	c.acquired = append(c.acquired, n+":"+kind)
	return nil
}
func (c *fakeCluster) ReleaseMaintenance(_ context.Context, n string) error {
	c.released = append(c.released, n)
	return nil
}
func (c *fakeCluster) CreateServer(_ context.Context, in CreateServerInput) error {
	if c.createErr != nil {
		return c.createErr
	}
	if _, ok := c.byName[in.Name]; ok {
		return ErrConflict
	}
	c.created[in.Name] = in
	info := &ServerInfo{Name: in.Name, Subdomain: in.Subdomain,
		AutostartPolicy: string(in.AutostartPolicy),
		DesiredState:    string(v1alpha1.DesiredStopped), Phase: string(v1alpha1.PhaseStopped),
		Image: in.Image, Software: serverSoftware(in.Software), Resources: *in.Resources.DeepCopy()}
	c.byName[in.Name] = info
	c.bySub[in.Subdomain] = info
	return nil
}
func (c *fakeCluster) PatchServerSpec(_ context.Context, n string, p ServerSpecPatch) error {
	info, ok := c.byName[n]
	if !ok {
		return ErrNotFound
	}
	if c.goneOnPatch {
		delete(c.byName, n)
		return ErrNotFound
	}
	if c.patchErr != nil {
		return c.patchErr
	}
	if p.setsStartupSettings() || p.ExtraPorts != nil {
		spec := c.startupSpecs[n]
		if p.setsStartupSettings() {
			if err := applyStartupSettings(&spec, p); err != nil {
				return err
			}
		}
		if p.ExtraPorts != nil {
			spec.ExtraPorts = append([]v1alpha1.ExtraPort(nil), (*p.ExtraPorts)...)
		}
		if err := v1alpha1.ValidateExtraPorts(spec); err != nil && p.ExtraPorts != nil {
			return newError(http.StatusBadRequest, "bad_extra_ports", "%s", err)
		}
		c.startupSpecs[n] = spec
		if p.ExtraPorts != nil {
			info.ExtraPorts, info.ExtraPortsPending = serverExtraPorts(&v1alpha1.MinecraftServer{Spec: spec})
		}
	}
	c.patched[n] = p
	if p.AutostartPolicy != nil {
		info.AutostartPolicy = string(*p.AutostartPolicy)
	}
	if p.IdleStopSeconds != nil {
		info.IdleStopSeconds = *p.IdleStopSeconds
	}
	if p.IdleAction != nil {
		info.IdleAction = string(*p.IdleAction)
	}
	if p.ResumeAfterHostRestart != nil {
		info.ResumeAfterHostRestart = *p.ResumeAfterHostRestart
	}
	if p.RestartOnCrash != nil {
		info.RestartOnCrash = *p.RestartOnCrash
	}
	if p.MaxCrashRestarts != nil {
		info.MaxCrashRestarts = *p.MaxCrashRestarts
	}
	if p.NotifyStarted != nil {
		info.Notify.Started = *p.NotifyStarted
	}
	if p.NotifyStopped != nil {
		info.Notify.Stopped = *p.NotifyStopped
	}
	if p.NotifyProblems != nil {
		info.Notify.Problems = *p.NotifyProblems
	}
	if p.DisplayName != nil {
		info.DisplayName = *p.DisplayName
	}
	if p.Image != nil {
		info.Image = *p.Image
	}
	if p.Software != nil {
		info.Software = serverSoftware(p.Software)
	} else if p.ClearSoftware {
		info.Software = nil
	}
	if p.JavaMemory != nil {
		info.JavaMemory = *p.JavaMemory
	}
	if p.StorageSize != nil {
		info.StorageSize = *p.StorageSize
	}
	if p.Resources != nil {
		info.Resources = *p.Resources.DeepCopy()
		info.Memory, info.CPU = "", ""
		if q, ok := p.Resources.Limits[corev1.ResourceMemory]; ok {
			info.Memory = q.String()
		}
		if q, ok := p.Resources.Limits[corev1.ResourceCPU]; ok {
			info.CPU = q.String()
		}
	}
	return nil
}

func (c *fakeCluster) ClearOwnerSettings(_ context.Context, name, uid string) error {
	c.clearedPorts = append(c.clearedPorts, name+"/"+uid)
	if c.clearPortsErr != nil {
		return c.clearPortsErr
	}
	info, ok := c.byName[name]
	if !ok {
		return nil
	}
	wantUID := info.UID
	if wantUID == "" {
		wantUID = "uid-" + name
	}
	if uid == "" || wantUID != uid {
		return ErrConflict
	}
	spec := c.startupSpecs[name]
	if info.AutostartPolicy != "" {
		spec.AutostartPolicy = v1alpha1.AutostartPolicy(info.AutostartPolicy)
	}
	if v1alpha1.ClearOwnerSettings(&spec) {
		info.AutostartPolicy = string(spec.AutostartPolicy)
	}
	c.startupSpecs[name] = spec
	info.ExtraPorts, info.ExtraPortsPending = nil, false
	return nil
}

type fakeConsole struct {
	reply      string
	err        error
	calls      int
	gotName    string
	gotCommand string
}

func (f *fakeConsole) RunCommand(_ context.Context, name, command string) (string, error) {
	f.calls++
	f.gotName, f.gotCommand = name, command
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

type staticExternal struct {
	p   *Principal
	err error
}

func (s staticExternal) Authenticate(*http.Request) (*Principal, error) { return s.p, s.err }

// okInternal admits every request as one caller (the proxy unless set).
type okInternal struct{ caller Caller }

func (o okInternal) Authenticate(*http.Request) (Caller, error) {
	if o.caller == "" {
		return CallerVelocity, nil
	}
	return o.caller, nil
}

func newTestAPI(repo Repo, cl Cluster) *API {
	return &API{Repo: repo, Cluster: cl, Internal: okInternal{}, RootDomain: testRoot,
		LobbyImage:              "felis/lobby:demo",
		DefaultMode:             ModeCommunity,
		CustomImagesByDefault:   true,
		AllowSubmissionsDefault: true,
		Now:                     func() time.Time { return time.Unix(1_700_000_000, 0) },
		AccessLog:               discardLog}
}

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func do(h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	recordContract(r, body, w)
	return w
}

var jsonHeader = map[string]string{"Content-Type": "application/json"}

func ctHeader(ct string) map[string]string { return map[string]string{"Content-Type": ct} }

func decodeErr(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var raw map[string]map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("error body not JSON: %v (%s)", err, w.Body.String())
	}
	return raw["error"]["code"]
}

func TestInternalFaceRequiresServiceToken(t *testing.T) {
	api := newTestAPI(newFakeRepo(), newFakeCluster())
	api.Internal = CallerTokens{CallerVelocity: "s3cr3t"}
	h := api.InternalHandler()

	if w := do(h, "GET", "/api/v1/servers", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: code = %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/api/v1/servers", "", map[string]string{"Authorization": "Bearer nope"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: code = %d, want 401", w.Code)
	}
	if w := do(h, "GET", "/api/v1/servers", "", map[string]string{"Authorization": "Bearer s3cr3t"}); w.Code != http.StatusOK {
		t.Fatalf("right token: code = %d, want 200", w.Code)
	}
}

func TestHealthzIsUnauthenticated(t *testing.T) {
	api := newTestAPI(newFakeRepo(), newFakeCluster())
	api.Internal = CallerTokens{CallerVelocity: "s3cr3t"}
	if w := do(api.InternalHandler(), "GET", "/healthz", "", nil); w.Code != http.StatusOK {
		t.Fatalf("healthz code = %d, want 200", w.Code)
	}
}

func TestReadyzPingsDependencies(t *testing.T) {
	repo := newFakeRepo()
	cl := newFakeCluster()
	api := newTestAPI(repo, cl)
	api.Internal = CallerTokens{CallerVelocity: "s3cr3t"}

	if w := do(api.InternalHandler(), "GET", "/readyz", "", nil); w.Code != http.StatusOK {
		t.Fatalf("readyz code = %d, want 200 when both deps are healthy (%s)", w.Code, w.Body.String())
	}

	repo.pingErr = errors.New("connection refused")
	if w := do(api.InternalHandler(), "GET", "/readyz", "", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz code = %d, want 503 when DB is down (%s)", w.Code, w.Body.String())
	}
	repo.pingErr = nil

	cl.pingErr = errors.New("cannot reach apiserver")
	if w := do(api.InternalHandler(), "GET", "/readyz", "", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz code = %d, want 503 when K8s API is down (%s)", w.Code, w.Body.String())
	}
}

func TestExternalFaceRequiresPrincipal(t *testing.T) {
	api := newTestAPI(newFakeRepo(), newFakeCluster())
	api.External = staticExternal{err: http.ErrNoCookie} // any auth error
	if w := do(api.ExternalHandler(), "GET", "/api/v1/me/servers", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", w.Code)
	}
}

func TestUnbindUserPasskeys(t *testing.T) {
	repo := newFakeRepo()
	api := newTestAPI(repo, newFakeCluster())

	ctx := context.Background()
	for _, id := range []string{"pk1", "pk2"} {
		if err := repo.CreatePasskeyCredential(ctx, PasskeyCredential{
			ID: id, UserID: "victim", CredentialID: "cred-" + id, PublicKey: "pub",
		}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}

	owner := &Principal{UserID: "owner1", Email: "owner@mc.example.net", Role: "owner", ViaAdminAccess: true}

	t.Run("owner unbinds every passkey", func(t *testing.T) {
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "DELETE", "/api/v1/users/victim/passkeys", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		creds, _ := repo.PasskeyCredentialsForUser(ctx, "victim")
		if len(creds) != 0 {
			t.Fatalf("passkeys remaining = %d, want 0", len(creds))
		}
	})

	t.Run("no passkeys is a 200 no-op, not a 404", func(t *testing.T) {
		api.External = staticExternal{p: owner}
		w := do(api.ExternalHandler(), "DELETE", "/api/v1/users/ghost/passkeys", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
	})

	t.Run("an Operator-grade admin is refused (owner-only)", func(t *testing.T) {
		api.External = staticExternal{p: &Principal{UserID: "op1", Role: "admin", ViaAdminAccess: true}}
		w := do(api.ExternalHandler(), "DELETE", "/api/v1/users/victim/passkeys", "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", w.Code)
		}
	})
}

func TestMeIdentity(t *testing.T) {
	get := func(p *Principal) map[string]any {
		api := newTestAPI(newFakeRepo(), newFakeCluster())
		api.External = staticExternal{p: p}
		w := do(api.ExternalHandler(), "GET", "/api/v1/me", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (body %s)", w.Code, w.Body.String())
		}
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
		}
		return got
	}

	t.Run("ordinary user: is_admin false", func(t *testing.T) {
		got := get(&Principal{UserID: "u1", Email: "u1@example.net", Role: "user"})
		if got["user_id"] != "u1" || got["role"] != "user" || got["is_admin"] != false {
			t.Fatalf("got %v, want user_id=u1 role=user is_admin=false", got)
		}
	})

	t.Run("admin via admin Access path: is_admin true", func(t *testing.T) {
		got := get(&Principal{UserID: "a1", Email: "a1@example.net", Role: "admin", ViaAdminAccess: true})
		if got["role"] != "admin" || got["is_admin"] != true {
			t.Fatalf("got %v, want role=admin is_admin=true", got)
		}
	})

	t.Run("admin via ordinary app path: is_admin false (graded ZT)", func(t *testing.T) {
		got := get(&Principal{UserID: "a1", Email: "a1@example.net", Role: "admin", ViaAdminAccess: false})
		if got["role"] != "admin" {
			t.Fatalf("role = %v, want admin", got["role"])
		}
		if got["is_admin"] != false {
			t.Fatalf("is_admin = %v, want false — the admin role alone must not grant admin tier "+
				"without the admin Access path", got["is_admin"])
		}
	})
}

func TestMyServersJoinsLiveState(t *testing.T) {
	repo := newFakeRepo()
	repo.mine = map[string][]MyServerView{"u1": {
		{Name: "mine", Subdomain: "mine", Owned: true, Phase: "Stopped"},
		{Name: "open", Subdomain: "open", Claimable: true, Phase: "Stopped"},
	}}
	cl := newFakeCluster()
	cl.list = []ServerInfo{
		{Name: "mine", DisplayName: "My World", Phase: "Running", DesiredState: "Running",
			AutostartPolicy: "ownerOnly", PlayersOnline: 2, PlayersMax: 20, PlayerCountUnknown: true,
			AutoRestarts: 3, StartGaveUp: true},
		{Name: "open", DisplayName: "Open World", Phase: "Running", DesiredState: "Running",
			AutostartPolicy: "public", PlayersMax: 10, PlayerCountUnknown: true,
			AutoRestarts: 3, StartGaveUp: true},
	}
	api := newTestAPI(repo, cl)
	api.External = staticExternal{p: &Principal{UserID: "u1", Role: "user"}}

	read := func() map[string]map[string]any {
		t.Helper()
		w := do(api.ExternalHandler(), "GET", "/api/v1/me/servers", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d (%s)", w.Code, w.Body.String())
		}
		var body struct {
			Servers []map[string]any `json:"servers"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		out := map[string]map[string]any{}
		for _, s := range body.Servers {
			out[s["name"].(string)] = s
		}
		return out
	}

	got := read()
	mine, open := got["mine"], got["open"]
	for k, want := range map[string]any{"displayName": "My World", "phase": "Running",
		"desiredState": "Running", "autostartPolicy": "ownerOnly", "playerCountUnknown": true,
		"playersOnline": float64(2), "playersMax": float64(20),
		"autoRestarts": float64(3), "startGaveUp": true} {
		if mine[k] != want {
			t.Errorf("own row %s = %v, want %v", k, mine[k], want)
		}
	}
	if open["displayName"] != "Open World" || open["phase"] != "Running" || open["playersMax"] != float64(10) {
		t.Errorf("claimable row public fields = %v", open)
	}
	for _, k := range []string{"desiredState", "autostartPolicy", "playerCountUnknown", "autoRestarts", "startGaveUp"} {
		if _, ok := open[k]; ok {
			t.Errorf("claimable row carries owner detail %s = %v", k, open[k])
		}
	}

	cl.listErr = errors.New("apiserver down")
	got = read()
	if got["mine"]["phase"] != "Stopped" || got["mine"]["playersOnline"] != float64(0) {
		t.Errorf("cluster down: own row = %v, want cached phase and 0 players", got["mine"])
	}
}

func TestFleetAdminRead(t *testing.T) {
	cl := newFakeCluster()
	cl.list = []ServerInfo{
		{Name: "survival", Phase: "Running", Ready: true},
		{Name: "creative", Phase: "Stopped"},
		{Name: "skyblock", Phase: "Running", Ready: true},
	}

	t.Run("plain user forbidden", func(t *testing.T) {
		api := newTestAPI(newFakeRepo(), cl)
		api.External = staticExternal{p: &Principal{UserID: "u", Role: "user"}}
		w := do(api.ExternalHandler(), "GET", "/api/v1/fleet", "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403 (a plain user must not read the fleet)", w.Code)
		}
	})

	t.Run("admin via ordinary app path forbidden (graded ZT)", func(t *testing.T) {
		api := newTestAPI(newFakeRepo(), cl)
		api.External = staticExternal{p: &Principal{UserID: "a1", Email: "a1@example.net",
			Role: "admin", ViaAdminAccess: false}}
		w := do(api.ExternalHandler(), "GET", "/api/v1/fleet", "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403 (admin role without the admin Access path)", w.Code)
		}
	})

	type fleetRow struct {
		Name         string `json:"name"`
		Owner        string `json:"owner"`
		Owned        bool   `json:"owned"`
		Claimable    bool   `json:"claimable"`
		OwnerUnknown bool   `json:"ownerUnknown"`
	}
	adminAPI := func(repo *fakeRepo) *API {
		api := newTestAPI(repo, cl)
		api.External = staticExternal{p: &Principal{UserID: "a1", Email: "a1@example.net",
			Role: "admin", ViaAdminAccess: true}}
		return api
	}
	readFleet := func(t *testing.T, api *API) []fleetRow {
		t.Helper()
		w := do(api.ExternalHandler(), "GET", "/api/v1/fleet", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		var got map[string][]fleetRow
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("body not JSON: %v", err)
		}
		return got["servers"]
	}

	t.Run("admin reads the whole fleet", func(t *testing.T) {
		rows := readFleet(t, adminAPI(newFakeRepo()))
		if len(rows) != 3 {
			t.Fatalf("servers = %d, want 3 (the fleet read must not be caller-scoped)", len(rows))
		}
	})

	t.Run("system services are marked read-only", func(t *testing.T) {
		sysCl := newFakeCluster()
		sysCl.list = []ServerInfo{
			{Name: "login", Phase: "Running", Ready: true},
			{Name: "lobby", Phase: "Running", Ready: true},
			{Name: "survival", Phase: "Stopped"},
		}
		api := newTestAPI(newFakeRepo(), sysCl)
		api.External = staticExternal{p: &Principal{UserID: "a1", Email: "a1@example.net",
			Role: "admin", ViaAdminAccess: true}}
		w := do(api.ExternalHandler(), "GET", "/api/v1/fleet", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
		}
		var got struct {
			Servers []struct {
				Name   string `json:"name"`
				System bool   `json:"system"`
			} `json:"servers"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("body not JSON: %v", err)
		}
		byName := map[string]bool{}
		for _, r := range got.Servers {
			byName[r.Name] = r.System
		}
		if !byName["login"] || !byName["lobby"] {
			t.Errorf("system flags = %+v, want login+lobby marked", byName)
		}
		if byName["survival"] {
			t.Errorf("survival marked system; only platform services are")
		}
	})

	t.Run("ownership comes from the account id", func(t *testing.T) {
		repo := newFakeRepo()
		repo.owners["survival"] = ServerOwnership{OwnerID: "a1", Owner: "a1-username"}
		repo.owners["creative"] = ServerOwnership{OwnerID: "u2", Owner: "alice@example.net"}
		repo.owners["skyblock"] = ServerOwnership{}
		byName := map[string]fleetRow{}
		for _, r := range readFleet(t, adminAPI(repo)) {
			byName[r.Name] = r
		}
		want := map[string]fleetRow{
			"survival": {Name: "survival", Owner: "a1-username", Owned: true},
			"creative": {Name: "creative", Owner: "alice@example.net"},
			"skyblock": {Name: "skyblock", Claimable: true},
		}
		for name, w := range want {
			if byName[name] != w {
				t.Errorf("%s = %+v, want %+v", name, byName[name], w)
			}
		}
	})

	t.Run("a server without a business row cannot be claimed", func(t *testing.T) {
		rows := readFleet(t, adminAPI(newFakeRepo()))
		for _, r := range rows {
			if r.Claimable || r.Owned || r.OwnerUnknown {
				t.Errorf("%s = %+v, want no claim state (no business row)", r.Name, r)
			}
		}
	})

	t.Run("system services are never claimable", func(t *testing.T) {
		sysCl := newFakeCluster()
		sysCl.list = []ServerInfo{{Name: "lobby", Phase: "Running", Ready: true}}
		repo := newFakeRepo()
		repo.owners["lobby"] = ServerOwnership{}
		api := newTestAPI(repo, sysCl)
		api.External = staticExternal{p: &Principal{UserID: "a1", Email: "a1@example.net",
			Role: "admin", ViaAdminAccess: true}}
		rows := readFleet(t, api)
		if len(rows) != 1 || rows[0].Claimable {
			t.Fatalf("rows = %+v, want lobby present and not claimable", rows)
		}
	})

	t.Run("owner lookup failure marks ownership unknown", func(t *testing.T) {
		repo := newFakeRepo()
		repo.owners["survival"] = ServerOwnership{OwnerID: "u2", Owner: "alice@example.net"} // would merge, but the lookup errors
		repo.owners["skyblock"] = ServerOwnership{}
		repo.ownersErr = fmt.Errorf("postgres unreachable")
		rows := readFleet(t, adminAPI(repo))
		if len(rows) != 3 {
			t.Fatalf("servers = %d, want 3 (a Postgres blip must not drop the fleet)", len(rows))
		}
		for _, r := range rows {
			if r.Owner != "" || r.Claimable || r.Owned || !r.OwnerUnknown {
				t.Fatalf("%s = %+v, want owner unknown and nothing to claim", r.Name, r)
			}
		}
	})
}

func TestJoinEvent(t *testing.T) {
	repo := newFakeRepo()
	repo.byName["survival"] = &ServerRecord{Name: "survival"}
	api := newTestAPI(repo, newFakeCluster())
	h := api.InternalHandler()

	t.Run("missing uuid 400", func(t *testing.T) {
		w := do(h, "POST", "/api/v1/internal/servers/survival/join-event", `{}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", w.Code)
		}
	})
	t.Run("records join", func(t *testing.T) {
		w := do(h, "POST", "/api/v1/internal/servers/survival/join-event",
			`{"mc_uuid":"11111111-1111-1111-1111-111111111111"}`, nil)
		if w.Code != http.StatusNoContent {
			t.Fatalf("code = %d, want 204 (%s)", w.Code, w.Body.String())
		}
		if len(repo.joins) != 1 {
			t.Fatalf("expected 1 recorded join, got %d", len(repo.joins))
		}
	})
	t.Run("unknown server 404", func(t *testing.T) {
		w := do(h, "POST", "/api/v1/internal/servers/missing/join-event",
			`{"mc_uuid":"11111111-1111-1111-1111-111111111111"}`, nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", w.Code)
		}
	})
}

func TestClaimStateMachine(t *testing.T) {
	user := &Principal{UserID: "u1", Email: "u1@example.net", Role: "user", ViaAdminAccess: false}

	t.Run("not linked -> 412", func(t *testing.T) {
		repo := newFakeRepo()
		api := newTestAPI(repo, newFakeCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusPreconditionFailed || decodeErr(t, w) != "not_linked" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
	})
	t.Run("over quota -> 403", func(t *testing.T) {
		repo := newFakeRepo()
		repo.linked["u1"] = true
		api := newTestAPI(repo, claimCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusForbidden || decodeErr(t, w) != "quota_exceeded" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
	})
	t.Run("atomic gate refusal -> 403 quota_exceeded", func(t *testing.T) {
		repo := newFakeRepo()
		repo.linked["u1"] = true
		repo.quota["u1"] = true
		repo.claimOK["survival"] = true
		repo.claimQuotaRefuse["survival"] = true
		api := newTestAPI(repo, claimCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusForbidden || decodeErr(t, w) != "quota_exceeded" {
			t.Fatalf("code = %d body %s, want 403 quota_exceeded", w.Code, w.Body.String())
		}
	})
	t.Run("already claimed -> 409", func(t *testing.T) {
		repo := newFakeRepo()
		repo.linked["u1"] = true
		repo.quota["u1"] = true
		repo.byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "u2"}
		repo.claimOK["survival"] = false // row exists but owner already set
		api := newTestAPI(repo, claimCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusConflict || decodeErr(t, w) != "already_claimed" {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if _, updated := repo.resourceUpdates["survival"]; updated {
			t.Fatalf("claim overwrote cached resources of an owned server: %+v", repo.resourceUpdates["survival"])
		}
	})
	t.Run("success -> 200 + audit", func(t *testing.T) {
		repo := newFakeRepo()
		repo.linked["u1"] = true
		repo.quota["u1"] = true
		repo.claimOK["survival"] = true
		api := newTestAPI(repo, claimCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if len(repo.audits) != 1 || repo.audits[0].Action != "claim" || repo.audits[0].Actor != "u1@example.net" {
			t.Fatalf("audit not written as expected: %+v", repo.audits)
		}
	})
	t.Run("gated on the server's real size, whatever the cache says", func(t *testing.T) {
		repo := newFakeRepo()
		repo.linked["u1"] = true
		repo.claimOK["survival"] = true
		repo.serverResources["survival"] = ResourceSpec{}
		api := newTestAPI(repo, claimCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusForbidden || decodeErr(t, w) != "quota_exceeded" {
			t.Fatalf("code = %d body %s, want 403 quota_exceeded", w.Code, w.Body.String())
		}
		want := ResourceSpec{CPUMilli: 2000, MemoryMB: 4096, StorageMB: 10240}
		if len(repo.quotaChecked) != 1 || repo.quotaChecked[0] != want {
			t.Errorf("quota checked against %+v, want [%+v]", repo.quotaChecked, want)
		}
		if got := repo.resourceUpdates["survival"]; got != want {
			t.Errorf("resource cache = %+v, want %+v", got, want)
		}
	})
	t.Run("the internal face is gated the same way", func(t *testing.T) {
		repo := newFakeRepo()
		repo.links[menuUUID] = "u1"
		repo.claimOK["survival"] = true
		api := newTestAPI(repo, claimCluster())
		w := internalClaim(api, `{"mc_uuid":"`+menuUUID+`"}`)
		if w.Code != http.StatusForbidden || decodeErr(t, w) != "quota_exceeded" {
			t.Fatalf("code = %d body %s, want 403 quota_exceeded", w.Code, w.Body.String())
		}
		want := ResourceSpec{CPUMilli: 2000, MemoryMB: 4096, StorageMB: 10240}
		if len(repo.quotaChecked) != 1 || repo.quotaChecked[0] != want {
			t.Errorf("quota checked against %+v, want [%+v]", repo.quotaChecked, want)
		}
		if got := repo.resourceUpdates["survival"]; got != want {
			t.Errorf("resource cache = %+v, want %+v", got, want)
		}
	})
	t.Run("a server the cluster does not have -> 404", func(t *testing.T) {
		repo := newFakeRepo()
		repo.linked["u1"] = true
		repo.quota["u1"] = true
		repo.claimOK["survival"] = true
		api := newTestAPI(repo, newFakeCluster())
		api.External = staticExternal{p: user}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/claim", "", nil)
		if w.Code != http.StatusNotFound {
			t.Fatalf("code = %d body %s, want 404", w.Code, w.Body.String())
		}
		if len(repo.audits) != 0 {
			t.Fatalf("a refused claim was audited: %+v", repo.audits)
		}
	})
}

// claimCluster holds the survival server a claim test claims: 2 CPUs, 4Gi of memory and a 10Gi world.
func claimCluster() *fakeCluster {
	cl := newFakeCluster()
	cl.byName["survival"] = &ServerInfo{Name: "survival", StorageSize: "10Gi", Resources: corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")},
	}}
	return cl
}

func TestWakeAutostartGate(t *testing.T) {
	mk := func(policy string) (*API, *fakeCluster) {
		repo := newFakeRepo()
		cl := newFakeCluster()
		cl.byName["survival"] = &ServerInfo{Name: "survival", AutostartPolicy: policy}
		api := newTestAPI(repo, cl)
		return api, cl
	}
	stranger := &Principal{UserID: "stranger", Role: "user"}

	t.Run("public: any user wakes", func(t *testing.T) {
		api, cl := mk("public")
		api.External = staticExternal{p: stranger}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
		if cl.desired["survival"] != v1alpha1.DesiredRunning {
			t.Fatalf("desiredState = %q, want Running", cl.desired["survival"])
		}
	})
	t.Run("ownerOnly: stranger forbidden", func(t *testing.T) {
		api, cl := mk("ownerOnly")
		api.External = staticExternal{p: stranger}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", w.Code)
		}
		if _, set := cl.desired["survival"]; set {
			t.Fatal("desiredState must not change on a forbidden wake")
		}
	})
	t.Run("ownerOnly: owner wakes", func(t *testing.T) {
		api, _ := mk("ownerOnly")
		api.Repo.(*fakeRepo).byName["survival"] = &ServerRecord{Name: "survival", OwnerID: "owner1"}
		api.External = staticExternal{p: &Principal{UserID: "owner1", Role: "user"}}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d body %s", w.Code, w.Body.String())
		}
	})
	t.Run("allowlist: only listed user wakes", func(t *testing.T) {
		api, _ := mk("allowlist")
		repo := api.Repo.(*fakeRepo)
		repo.allowlist["survival"] = map[string]bool{"friend": true}
		api.External = staticExternal{p: &Principal{UserID: "friend", Role: "user"}}
		if w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusAccepted {
			t.Fatalf("listed user: code = %d", w.Code)
		}
		api.External = staticExternal{p: stranger}
		if w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusForbidden {
			t.Fatalf("stranger: code = %d, want 403", w.Code)
		}
	})
}

func TestWakeCooldown(t *testing.T) {
	repo := newFakeRepo()
	cl := newFakeCluster()
	cl.byName["survival"] = &ServerInfo{Name: "survival", AutostartPolicy: "public"}
	api := newTestAPI(repo, cl)
	api.WakeCooldown = time.Minute
	api.External = staticExternal{p: &Principal{UserID: "u", Role: "user"}}
	h := api.ExternalHandler()

	if w := do(h, "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusAccepted {
		t.Fatalf("first wake code = %d", w.Code)
	}
	if w := do(h, "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second wake code = %d, want 429", w.Code)
	}
}

func TestWakeRunningCap(t *testing.T) {
	capAPI := func(cap, running int) (*API, *fakeCluster) {
		cl := newFakeCluster()
		target := &ServerInfo{Name: "survival", AutostartPolicy: "public",
			DesiredState: string(v1alpha1.DesiredStopped)}
		cl.byName["survival"] = target
		cl.list = []ServerInfo{*target}
		for i := 0; i < running; i++ {
			cl.list = append(cl.list, ServerInfo{Name: fmt.Sprintf("running-%d", i),
				DesiredState: string(v1alpha1.DesiredRunning)})
		}
		api := newTestAPI(newFakeRepo(), cl)
		api.MaxRunningServers = cap
		api.External = staticExternal{p: &Principal{UserID: "u", Role: "user"}}
		return api, cl
	}

	t.Run("at cap: wake rejected with 503 at_capacity", func(t *testing.T) {
		api, cl := capAPI(2, 2)
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("code = %d, want 503", w.Code)
		}
		if code := decodeErr(t, w); code != "at_capacity" {
			t.Fatalf("error code = %q, want at_capacity", code)
		}
		if _, set := cl.desired["survival"]; set {
			t.Fatal("desiredState must not change when the cluster is at capacity")
		}
	})

	t.Run("below cap: wake accepted", func(t *testing.T) {
		api, cl := capAPI(3, 2)
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202", w.Code)
		}
		if cl.desired["survival"] != v1alpha1.DesiredRunning {
			t.Fatalf("desired = %q, want Running", cl.desired["survival"])
		}
	})

	t.Run("cap disabled (0): wake accepted even when many run", func(t *testing.T) {
		api, _ := capAPI(0, 5)
		if w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202", w.Code)
		}
	})

	t.Run("already-Running target re-wakes despite a full cap (idempotent)", func(t *testing.T) {
		api, cl := capAPI(2, 2)
		cl.byName["survival"].DesiredState = string(v1alpha1.DesiredRunning)
		if w := do(api.ExternalHandler(), "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202 (idempotent re-wake)", w.Code)
		}
	})
}

func TestWakeCooldownNotBurnedAtCapacity(t *testing.T) {
	cl := newFakeCluster()
	target := &ServerInfo{Name: "survival", AutostartPolicy: "public",
		DesiredState: string(v1alpha1.DesiredStopped)}
	cl.byName["survival"] = target
	cl.list = []ServerInfo{*target, {Name: "other", DesiredState: string(v1alpha1.DesiredRunning)}}
	api := newTestAPI(newFakeRepo(), cl)
	api.WakeCooldown = time.Minute
	api.MaxRunningServers = 1
	api.External = staticExternal{p: &Principal{UserID: "u", Role: "user"}}
	h := api.ExternalHandler()

	if w := do(h, "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("at-capacity wake code = %d, want 503", w.Code)
	}
	if _, set := cl.desired["survival"]; set {
		t.Fatal("desiredState must not change when refused at capacity")
	}

	cl.list = []ServerInfo{*target}
	if w := do(h, "POST", "/api/v1/servers/survival/wake", "", nil); w.Code != http.StatusAccepted {
		t.Fatalf("post-capacity wake code = %d, want 202 (the 503 must not burn the cooldown)", w.Code)
	}
	if cl.desired["survival"] != v1alpha1.DesiredRunning {
		t.Fatalf("desired = %q, want Running", cl.desired["survival"])
	}
}

func TestAdminBoundary(t *testing.T) {
	api := newTestAPI(newFakeRepo(), newFakeCluster())

	t.Run("user role rejected before handler", func(t *testing.T) {
		api.External = staticExternal{p: &Principal{UserID: "u", Role: "user", ViaAdminAccess: false}}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers", `{}`, nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", w.Code)
		}
	})
	t.Run("admin role without admin access rejected", func(t *testing.T) {
		api.External = staticExternal{p: &Principal{UserID: "a", Role: "admin", ViaAdminAccess: false}}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers", `{}`, nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("role=admin but panel path: code = %d, want 403", w.Code)
		}
	})
	t.Run("admin via admin-access reaches handler", func(t *testing.T) {
		api.External = staticExternal{p: &Principal{UserID: "a", Role: "admin", ViaAdminAccess: true}}
		w := do(api.ExternalHandler(), "POST", "/api/v1/servers", `{}`, nil)
		if w.Code == http.StatusForbidden {
			t.Fatalf("admin via admin-access must reach the handler, got 403")
		}
	})
}

func TestOpConsoleDoorGate(t *testing.T) {
	opHost := "op.console." + testRoot
	playerHost := "console." + testRoot

	newAPI := func(p *Principal) *API {
		a := newTestAPI(newFakeRepo(), newFakeCluster())
		a.AdminHostname = opHost
		a.External = staticExternal{p: p}
		return a
	}

	t.Run("non-admin on op.console refused at the door", func(t *testing.T) {
		a := newAPI(&Principal{UserID: "u", Role: "user", ViaAdminAccess: false})
		w := do(a.ExternalHandler(), "GET", "https://"+opHost+"/api/v1/me", "", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("non-admin on op.console: code = %d, want 403 (staff-only door)", w.Code)
		}
	})
	t.Run("same non-admin on the player console passes the door", func(t *testing.T) {
		a := newAPI(&Principal{UserID: "u", Role: "user", ViaAdminAccess: false})
		w := do(a.ExternalHandler(), "GET", "https://"+playerHost+"/api/v1/me", "", nil)
		if w.Code == http.StatusForbidden {
			t.Fatalf("player console must not be gated by the op.console door, got 403")
		}
	})
	t.Run("admin on op.console reaches the handler", func(t *testing.T) {
		a := newAPI(&Principal{UserID: "a", Role: "admin", ViaAdminAccess: true})
		w := do(a.ExternalHandler(), "GET", "https://"+opHost+"/api/v1/me", "", nil)
		if w.Code == http.StatusForbidden {
			t.Fatalf("admin must pass the op.console door, got 403")
		}
	})
}

func TestSessionAuthOwnerGetsAdminAccess(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["owner"] = &StaffUser{ID: "u1", Email: "owner@" + testRoot, Role: "owner"}
	token := "session-token"
	repo.sessions[hashCookie(token)] = &fakeSession{userID: "u1", expiresAt: time.Now().Add(time.Hour)}
	auth := SessionAuth{Repo: repo, RootDomain: testRoot, AdminHostname: "op.console." + testRoot}

	r := httptest.NewRequest("GET", "https://op.console."+testRoot+"/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	p, err := auth.Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if !p.ViaAdminAccess || !p.IsOwner() {
		t.Fatalf("owner via local session on op.console must carry admin access AND IsOwner, got %+v", p)
	}
}

func TestErrorEnvelopeHasRequestID(t *testing.T) {
	api := newTestAPI(newFakeRepo(), newFakeCluster())
	api.External = staticExternal{p: &Principal{UserID: "u", Role: "user"}}
	w := do(api.ExternalHandler(), "GET", "/api/v1/servers/survival/status", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", w.Code)
	}
	if w.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id response header")
	}
	var raw map[string]map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("body not JSON: %v", err)
	}
	if raw["error"]["request_id"] == "" {
		t.Fatal("error envelope missing request_id")
	}
}

func TestSessionAuthUsesConfiguredAdminHostname(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["owner"] = &StaffUser{ID: "u1", Email: "owner@mc.example.net", Role: "admin"}
	token := "session-token"
	repo.sessions[hashCookie(token)] = &fakeSession{userID: "u1", expiresAt: time.Now().Add(time.Hour)}
	auth := SessionAuth{Repo: repo, RootDomain: "old.example.net", AdminHostname: "op.console.mc.example.net"}

	r := httptest.NewRequest("GET", "https://op.console.mc.example.net/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	p, err := auth.Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if !p.ViaAdminAccess {
		t.Fatalf("configured admin hostname should grant admin-path access, got %+v", p)
	}

	r = httptest.NewRequest("GET", "https://op.console.old.example.net/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	p, err = auth.Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate fallback host: %v", err)
	}
	if p.ViaAdminAccess {
		t.Fatalf("root-domain fallback host must not grant admin-path access when admin_hostname is configured")
	}

	r = httptest.NewRequest("GET", "https://10.0.0.4:30443/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	p, err = auth.Authenticate(r)
	if err != nil {
		t.Fatalf("Authenticate private IP host: %v", err)
	}
	if p.ViaAdminAccess {
		t.Fatalf("an unnamed private IP must not grant admin-path access, got %+v", p)
	}
}

func TestHostIsAdminConsole(t *testing.T) {
	cases := []struct {
		name, host, root, panel, admin string
		want                           bool
	}{
		{"configured name", "op.console.mc.example.net", "mc.example.net", "", "op.console.mc.example.net", true},
		{"configured name with port and case", "OP.Console.mc.example.net:30443", "mc.example.net", "", "op.console.mc.example.net", true},
		{"fallback name", "op.console.mc.example.net", "mc.example.net", "", "", true},
		{"player console", "console.mc.example.net", "mc.example.net", "", "", false},
		{"nip.io embedded IP", "10.0.0.6:30443", "10.0.0.6.nip.io", "", "op.console.10.0.0.6.nip.io", true},
		{"sslip.io embedded IP", "192.168.1.20", "192.168.1.20.sslip.io", "", "", true},
		{"other private IP on a nip.io install", "10.0.0.7:30443", "10.0.0.6.nip.io", "", "", false},
		{"loopback on a nip.io install", "127.0.0.1:30443", "10.0.0.6.nip.io", "", "", false},
		{"loopback on a named domain", "127.0.0.1:30443", "mc.example.net", "", "", false},
		{"private IP on a named domain", "10.0.0.5", "mc.example.net", "", "", false},
		{"IPv6 ULA on a named domain", "[fd00::5]:30443", "mc.example.net", "", "", false},
		{"admin_hostname set to an IP", "10.0.0.5:30443", "mc.example.net", "", "10.0.0.5", true},
		{"admin_hostname IPv6", "[fd00::5]:30443", "mc.example.net", "", "fd00::5", true},
		{"admin_hostname IPv6 on the default port", "[fd00::5]", "mc.example.net", "", "fd00::5", true},
		{"another IP than admin_hostname's", "10.0.0.6", "mc.example.net", "", "10.0.0.5", false},
		{"single-origin IPv4 on unconfigured domain", "10.0.0.5", "", "", "", true},
		{"single-origin IPv4 with port", "10.0.0.5:30443", "", "", "", true},
		{"single-origin IPv6 with port", "[fd00::5]:30443", "", "", "", true},
		{"single-origin localhost", "localhost:30443", "", "", "", true},
		{"single-origin rejects spoofed domain", "evil.example.com", "", "", "", false},
		{"single-origin rejects empty host", "", "", "", "", false},
		{"player-only host rejects IP", "10.0.0.5", "", "console.example.com", "", false},
		{"player-only host rejects player name", "console.example.com", "", "console.example.com", "", false},
	}
	for _, tc := range cases {
		r := httptest.NewRequest("GET", "/api/v1/me", nil)
		r.Host = tc.host
		if got := hostIsAdminConsole(r, tc.root, tc.panel, tc.admin); got != tc.want {
			t.Errorf("%s: Host %q root %q panel %q admin %q = %v, want %v", tc.name, tc.host, tc.root, tc.panel, tc.admin, got, tc.want)
		}
	}
}

func TestSingleOriginIPModeAllowsOwnerSetupAndIsolatesPlayers(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.staff["owner"] = &StaffUser{ID: "o1", Username: "owner", Role: "owner"}
	repo.staff["player"] = &StaffUser{ID: "p1", Username: "player", Role: "user"}
	repo.sessions[hashCookie("owner-tok")] = &fakeSession{
		userID:    "o1",
		expiresAt: time.Now().Add(time.Hour),
		reauthAt:  time.Now(),
	}
	repo.sessions[hashCookie("player-tok")] = &fakeSession{
		userID:    "p1",
		expiresAt: time.Now().Add(time.Hour),
	}

	a := newTestAPI(repo, newFakeCluster())
	a.NodeControl = &fakeNodeControl{host: json.RawMessage(hostOverviewFixture)}
	a.MailSettings = &MailSettings{Repo: repo}
	a.External = SessionAuth{Repo: repo}

	doHost := func(method, host, path, tok string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://"+host+path, nil)
		r.Host = host
		r.Header.Set("Cookie", sessionCookieName+"="+tok)
		w := httptest.NewRecorder()
		a.ExternalHandler().ServeHTTP(w, r)
		return w
	}

	for _, path := range []string{"/api/v1/settings/node-control", "/api/v1/platform/host", "/api/v1/settings/smtp"} {
		if w := doHost("GET", "10.0.0.5:30443", path, "owner-tok"); w.Code != http.StatusOK {
			t.Fatalf("owner %s on single-origin IP = %d %s, want 200", path, w.Code, w.Body.String())
		}
		if w := doHost("GET", "evil.example.com", path, "owner-tok"); w.Code != http.StatusForbidden {
			t.Fatalf("owner %s with spoofed domain Host = %d, want 403", path, w.Code)
		}
	}

	if w := doHost("GET", "10.0.0.5:30443", "/api/v1/me", "player-tok"); w.Code != http.StatusOK {
		t.Fatalf("player /api/v1/me on single-origin IP = %d %s, want 200", w.Code, w.Body.String())
	} else {
		var me map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &me); err != nil {
			t.Fatalf("decode /api/v1/me: %v", err)
		}
		if me["is_admin"] != false || me["is_owner"] != false {
			t.Fatalf("player /api/v1/me escalated privileges: %+v", me)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v1/settings/node-control"},
		{"GET", "/api/v1/platform/host"},
		{"POST", "/api/v1/servers"},
	} {
		if w := doHost(tc.method, "10.0.0.5:30443", tc.path, "player-tok"); w.Code != http.StatusForbidden {
			t.Fatalf("player %s %s on single-origin IP = %d, want 403", tc.method, tc.path, w.Code)
		}
	}

	// Once a domain is configured, bare IP no longer grants admin context and dedicated operator hosts reject players.
	a.RootDomain = "example.com"
	a.External = SessionAuth{Repo: repo, RootDomain: "example.com"}
	if w := doHost("GET", "10.0.0.5:30443", "/api/v1/settings/node-control", "owner-tok"); w.Code != http.StatusForbidden {
		t.Fatalf("owner on bare IP after domain configured = %d, want 403", w.Code)
	}
	if w := doHost("GET", "op.console.example.com", "/api/v1/me", "player-tok"); w.Code != http.StatusForbidden {
		t.Fatalf("player on operator console host = %d, want 403", w.Code)
	}
}

func TestSessionAuthIgnoresAccessAssertions(t *testing.T) {
	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	auth := SessionAuth{Repo: repo, RootDomain: "mc.example.net"}
	r := httptest.NewRequest("GET", "https://op.console.mc.example.net/api/v1/me", nil)
	r.Header.Set("Cf-Access-Jwt-Assertion", "eyJhbGciOiJSUzI1NiJ9.eyJmZWxpc19yb2xlIjoib3duZXIifQ.sig")
	r.Header.Set("Authorization", "Bearer eyJhbGciOiJSUzI1NiJ9.eyJmZWxpc19yb2xlIjoib3duZXIifQ.sig")
	if p, err := auth.Authenticate(r); err == nil {
		t.Fatalf("authenticated %+v without a session", p)
	}
}

func TestSessionAuthOutageIs503Not401(t *testing.T) {
	apiWith := func(repo *fakeRepo) *API {
		a := newTestAPI(repo, newFakeCluster())
		a.External = SessionAuth{Repo: repo, RootDomain: testRoot, AdminHostname: "op.console." + testRoot}
		return a
	}
	cookie := map[string]string{"Cookie": sessionCookieName + "=any"}
	outage := errors.New("dial tcp 10.0.0.5:5432: connect: connection refused")

	repo := newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.failGetSetting = outage
	if w := do(apiWith(repo).ExternalHandler(), "GET", "/api/v1/me", "", cookie); w.Code != http.StatusServiceUnavailable || decodeErr(t, w) != "auth_unavailable" {
		t.Fatalf("settings read outage = %d body %s, want 503 auth_unavailable", w.Code, w.Body.String())
	}

	repo = newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	repo.failSessionUser = outage
	if w := do(apiWith(repo).ExternalHandler(), "GET", "/api/v1/me", "", cookie); w.Code != http.StatusServiceUnavailable || decodeErr(t, w) != "auth_unavailable" {
		t.Fatalf("session read outage = %d body %s, want 503 auth_unavailable", w.Code, w.Body.String())
	}

	repo = newFakeRepo()
	repo.settings[LocalAuthEnabledKey] = []byte("true")
	if w := do(apiWith(repo).ExternalHandler(), "GET", "/api/v1/me", "", cookie); w.Code != http.StatusUnauthorized || decodeErr(t, w) != "unauthorized" {
		t.Fatalf("missing session = %d body %s, want 401 unauthorized", w.Code, w.Body.String())
	}
}
