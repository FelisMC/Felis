package api

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

const testPasskeyDomain = "console." + testRoot

type fakeRepo struct {
	apiTokens    []fakeAPIToken
	approvals    []Approval
	bySub        map[string]*ServerRecord
	byName       map[string]*ServerRecord
	linked       map[string]bool
	quota        map[string]bool
	allowlist    map[string]map[string]bool // name -> user_id -> on list (web face)
	allowUUID    map[string]map[string]bool // name -> mc_uuid -> on list (UUID-keyed server_allowlist)
	allowEntries map[string][]AllowlistEntry
	allowlistErr error
	mine         map[string][]MyServerView
	owners       map[string]ServerOwnership // name -> claim state; unclaimed has empty OwnerID
	ownersErr    error
	noticeTo     map[string][]string
	noticeToErr  error
	claimOK      map[string]bool // name -> claim succeeds; absent name -> ErrNotFound
	assignOver   []QuotaExcess
	assignErr    error
	restored     []string
	// claimQuotaRefuse refuses a name whose advisory pre-check already passed.
	claimQuotaRefuse       map[string]bool
	migrateQuotaRefuse     map[string]bool
	restoredSinceRebuild   map[string]string
	serverResources        map[string]ResourceSpec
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
	linkUnconfirmed        map[string]bool         // mc_uuid linked by lookup or by an admin, without an in-game code
	backups                []fakeBackup
	worldChanged           map[string]time.Time
	backupListOpts         BackupListOpts          // the last AllBackups or BackupsForUser options
	staff                  map[string]*StaffUser   // username -> staff login row
	sessions               map[string]*fakeSession // token_hash -> session
	settings               map[string][]byte       // key -> jsonb value
	failSessionUser        error
	failTouchSession       error
	failRevokeOthers       error
	failGetSetting         error
	failRedeemSetup        error
	failUserDetail         error
	otps                   map[string]*fakeEmailOTP
	otpSeq                 int                       // insertion order; a frozen clock mints several codes at one instant
	otpBudget              map[string]*fakeOTPBudget // keyed user|purpose
	opLogins               map[string]*fakeOpLogin
	setupTokens            map[string]fakeSetupToken
	blacklist              map[string]bool // mc_uuid -> barred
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
	thirdPartyNames        map[string][3]string // mc_uuid -> profile name, in-game name, sources revision
	skins                  map[string]string    // mc_uuid -> skin URL
	fakeQuotas             map[string]*QuotaView
	deletedIDs             map[string]bool // soft-deleted user ids, kept dead for the liveness guards
	pingErr                error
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

type fakeOTPBudget struct {
	windowStart time.Time
	failures    int
}

func (f *fakeRepo) OTPLockedUntil(_ context.Context, userID, purpose, deviceID string, now time.Time) (time.Time, error) {
	b := f.otpBudget[userID+"|"+otpBudgetKey(purpose, deviceID)]
	if b == nil {
		return time.Time{}, nil
	}
	return otpLockEnd(b.windowStart, b.failures, now), nil
}

// chargeOTP charges one wrong guess to each open code and to the budget.
func (f *fakeRepo) chargeOTP(open []*fakeEmailOTP, userID, budget string, now time.Time) error {
	for _, o := range open {
		o.attempts++
	}
	key := userID + "|" + budget
	b := f.otpBudget[key]
	if b == nil || !b.windowStart.Add(otpFailureWindow).After(now) || b.windowStart.After(now.Add(factorClockTolerance)) {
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
}

type fakeBackup struct {
	view         BackupView
	ref          string
	sha256       string
	sinceRebuild bool
	guarded      bool
}

type fakeLinkCode struct {
	mcUUID     string
	authSource string
	expiresAt  time.Time
	linkOnly   bool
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
		linkUnconfirmed:   map[string]bool{},
		staff:             map[string]*StaffUser{},
		sessions:          map[string]*fakeSession{},
		settings:          map[string][]byte{},
		otps:              map[string]*fakeEmailOTP{},
		otpBudget:         map[string]*fakeOTPBudget{},
		opLogins:          map[string]*fakeOpLogin{},
		setupTokens:       map[string]fakeSetupToken{},
		blacklist:         map[string]bool{},
		thirdPartyNames:   map[string][3]string{},
		skins:             map[string]string{},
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

func (f *fakeRepo) QuotaCheck(_ context.Context, userID string, _ string, incoming ResourceSpec) error {
	f.quotaChecked = append(f.quotaChecked, incoming)
	if !f.quota[userID] {
		return ErrQuotaExceeded
	}
	return nil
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
		if err := authorizeUnownedResize(prev, next, policy); err != nil {
			return ResourceSpec{}, err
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
		if resizeNeedsCPU(quotaCaps{MaxCPU: maxCPU, Source: source}, prev, next, policy) {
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
			return ResourceSpec{}, ErrResizeNoQuota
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

func (f *fakeRepo) CreateLinkOnlyCode(_ context.Context, code, mcUUID, authSource string, expiresAt time.Time) error {
	f.linkCodes[code] = fakeLinkCode{mcUUID: mcUUID, authSource: authSource, expiresAt: expiresAt, linkOnly: true}
	return nil
}

func (f *fakeRepo) VerifyLinkCode(_ context.Context, userID, code string, now time.Time) (string, string, error) {
	rec, ok := f.linkCodes[code]
	if !ok || !rec.expiresAt.After(now) {
		return "", "", ErrLinkCodeInvalid
	}
	if existing, ok := f.links[rec.mcUUID]; ok && existing != userID {
		// A disabled account keeps its link, so a lockout cannot be bypassed.
		if !f.seededDeleted(existing) && !f.unprovenStaffLink(rec.mcUUID) {
			delete(f.linkCodes, code)
			return "", "", ErrConflict
		}
	}
	f.links[rec.mcUUID] = userID
	f.linkAuthSource[rec.mcUUID] = rec.authSource
	delete(f.linkUnconfirmed, rec.mcUUID)
	f.linked[userID] = true
	delete(f.linkCodes, code)
	return rec.mcUUID, rec.authSource, nil
}

func (f *fakeRepo) unprovenStaffLink(mcUUID string) bool {
	userID, linked := f.links[mcUUID]
	if !linked || !f.linkUnconfirmed[mcUUID] || f.seededDead(userID) {
		return false
	}
	u, err := f.UserByID(context.Background(), userID)
	return err == nil && staffRole(u.Role)
}

// RedeemPlayerBindCode diverges from PG on an orphan link (its users row gone), which the FK makes unreachable in production.
func (f *fakeRepo) RedeemPlayerBindCode(_ context.Context, newUserID, code string, notStaff bool, now time.Time) (BindRedemption, error) {
	rec, ok := f.linkCodes[code]
	if !ok || !rec.expiresAt.After(now) {
		return BindRedemption{}, ErrLinkCodeInvalid
	}
	unproven := f.unprovenStaffLink(rec.mcUUID)
	if unproven && !notStaff {
		return BindRedemption{}, ErrStaffLinkUnproven
	}
	b := BindRedemption{MCUUID: rec.mcUUID, AuthSource: rec.authSource}
	existing, linked := f.links[rec.mcUUID]
	if linked && !unproven {
		for _, u := range f.staff { // resolve the linked identity to check its role
			if u.ID == existing && u.Role != "user" {
				return BindRedemption{}, ErrPlayerBindForbidden
			}
		}
		if f.seededDead(existing) {
			return BindRedemption{}, ErrPlayerAccountRetired
		}
		if rec.linkOnly {
			return BindRedemption{}, ErrCodeLinkOnly
		}
		delete(f.linkUnconfirmed, rec.mcUUID)
		delete(f.linkCodes, code)
		b.UserID = existing
		return b, nil
	}
	if newUserID == "" {
		return BindRedemption{}, ErrPlayerNotLinked
	}
	if u, exists := f.staff[rec.mcUUID]; exists {
		if u.Role != "user" {
			return BindRedemption{}, ErrPlayerBindForbidden
		}
		return BindRedemption{}, ErrPlayerAccountRetired
	}
	f.staff[rec.mcUUID] = &StaffUser{ID: newUserID, Username: rec.mcUUID, Role: "user"}
	f.links[rec.mcUUID] = newUserID
	f.linkAuthSource[rec.mcUUID] = rec.authSource
	delete(f.linkUnconfirmed, rec.mcUUID)
	f.linked[newUserID] = true
	delete(f.linkCodes, code)
	b.UserID, b.ReplacedStaffID = newUserID, existing
	return b, nil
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

func (f *fakeRepo) VerifyEmailOTP(_ context.Context, userID, purpose, codeHash string, now time.Time, keep KeptAccess) (string, int, error) {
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
		return "", 0, ErrOTPInvalid
	}
	if !live.expiresAt.After(now) {
		return "", 0, ErrOTPInvalid
	}
	if until, _ := f.OTPLockedUntil(context.Background(), userID, purpose, "", now); !until.IsZero() {
		return "", 0, &OTPAccountLockedError{Until: until}
	}
	if live.attempts >= otpMaxAttempts {
		return "", 0, ErrOTPLocked
	}
	if live.codeHash != codeHash {
		return "", 0, f.chargeOTP([]*fakeEmailOTP{live}, userID, purpose, now)
	}
	// Another verified holder of the address yields ErrEmailTaken and leaves the code live.
	for _, u := range f.staff {
		if u.ID != userID && u.EmailVerified && strings.EqualFold(u.Email, live.email) {
			return "", 0, ErrEmailTaken
		}
	}
	live.consumed = true
	ended := 0
	for _, u := range f.staff { // flip the user row verified (UPDATE users ...)
		if u.ID == userID {
			if u.EmailVerified && !strings.EqualFold(u.Email, live.email) {
				ended = f.revokeOtherAccess(userID, keep)
			}
			u.Email = live.email
			u.EmailVerified = true
		}
	}
	return live.email, ended, nil
}

func (f *fakeRepo) signInMethods(userID string, on SignInSupport) signInMethods {
	var m signInMethods
	for _, u := range f.staff {
		if u.ID == userID {
			m.role, m.username, m.emailVerified = u.Role, u.Username, u.EmailVerified
		}
	}
	m.email = m.emailVerified && on.Mail
	rec, ok := f.totps[userID]
	m.totp = ok && !rec.Pending && on.OpensTOTP(userID, rec.SecretEnc)
	m.password = isOwnerRole(m.role) && f.ownerPasswords[userID] != "" &&
		parseOwnerPasswordFallbackSetting(f.settings[ownerPasswordFallbackSettingKey])
	for _, c := range f.passkeyCreds {
		if on.Passkeys && c.UserID == userID && c.Domain == on.PasskeyDomain && c.UserVerified {
			m.passkeys++
		}
	}
	if !staffRole(m.role) && f.linked[userID] {
		m.links = 1
	}
	return m
}

func (f *fakeRepo) ChangeOwnEmail(_ context.Context, userID, email string, on SignInSupport, keep KeptAccess) (int, error) {
	left := f.signInMethods(userID, on)
	left.email = false
	if left.emailVerified && !left.signsIn() {
		return 0, ErrLastLoginMethod
	}
	for _, u := range f.staff {
		if u.ID != userID {
			continue
		}
		u.Email, u.EmailVerified = email, false
		if !left.emailVerified {
			return 0, nil
		}
		return f.revokeOtherAccess(userID, keep), nil
	}
	return 0, ErrNotFound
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

func (f *fakeRepo) DeletePasskeyCredential(_ context.Context, userID, id string, on SignInSupport, keep KeptAccess) (int, error) {
	c, ok := f.passkeyCreds[id]
	if !ok || c.UserID != userID {
		return 0, ErrNotFound
	}
	usable := 0
	for _, other := range f.passkeyCreds {
		if other.UserID == userID && other.Domain == on.PasskeyDomain {
			usable++
		}
	}
	m := f.signInMethods(userID, on)
	if c.Domain == on.PasskeyDomain && usable == 1 && !m.email && !m.totp && !m.password {
		return 0, ErrLastPasskey
	}
	delete(f.passkeyCreds, id)
	return f.revokeOtherAccess(userID, keep), nil
}

func (f *fakeRepo) DeleteAllPasskeyCredentialsForUser(_ context.Context, userID string) error {
	for id, c := range f.passkeyCreds {
		if c.UserID == userID {
			delete(f.passkeyCreds, id)
		}
	}
	return nil
}

func (f *fakeRepo) StageTOTP(_ context.Context, userID string, secretEnc []byte, now time.Time) error {
	if f.totps == nil {
		f.totps = make(map[string]TOTPRecord)
	}
	if rec, ok := f.totps[userID]; ok && !rec.Pending {
		rec.NextSecretEnc, rec.NextCreatedAt = bytes.Clone(secretEnc), now
		f.totps[userID] = rec
		return nil
	}
	f.totps[userID] = TOTPRecord{UserID: userID, SecretEnc: bytes.Clone(secretEnc), Pending: true, LastUsedStep: -1, CreatedAt: now}
	return nil
}

func (f *fakeRepo) GetTOTP(_ context.Context, userID string) (TOTPRecord, error) {
	rec, ok := f.totps[userID]
	if !ok {
		return TOTPRecord{}, ErrNotFound
	}
	return rec, nil
}

func (f *fakeRepo) ConfirmTOTP(_ context.Context, userID string, secretEnc []byte, step int64, now time.Time, keep *KeptAccess) (int, error) {
	rec := f.totps[userID]
	if staged, _, ok := rec.enrolling(); !ok || !bytes.Equal(staged, secretEnc) {
		return 0, ErrNotFound
	}
	rec.SecretEnc, rec.NextSecretEnc = bytes.Clone(secretEnc), nil
	rec.Pending = false
	rec.LastUsedStep = step
	t := now
	rec.ConfirmedAt = &t
	f.totps[userID] = rec
	if keep == nil {
		return 0, nil
	}
	return f.revokeOtherAccess(userID, *keep), nil
}

func (f *fakeRepo) ConsumeTOTPStep(_ context.Context, userID string, secretEnc []byte, step int64) (bool, error) {
	rec, ok := f.totps[userID]
	if !ok || rec.Pending || rec.LastUsedStep >= step || !bytes.Equal(rec.SecretEnc, secretEnc) {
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

func (f *fakeRepo) RemoveOwnTOTP(_ context.Context, userID string, on SignInSupport, keep KeptAccess) (int, error) {
	left := f.signInMethods(userID, on)
	left.totp = false
	if !left.signsIn() {
		return 0, ErrLastLoginMethod
	}
	delete(f.totps, userID)
	return f.revokeOtherAccess(userID, keep), nil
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

func (f *fakeRepo) SetOwnerPasswordFallback(_ context.Context, userID, hash string, keep KeptAccess) (int, error) {
	role := ""
	for _, u := range f.staff {
		if u.ID == userID {
			role = u.Role
			break
		}
	}
	if !isOwnerRole(role) || f.deletedIDs[userID] {
		return 0, ErrNotFound
	}
	if f.ownerPasswords == nil {
		f.ownerPasswords = make(map[string]string)
	}
	if f.settings == nil {
		f.settings = make(map[string][]byte)
	}
	replaces := f.ownerPasswords[userID] != ""
	flagEnabled := hash != ""
	if flagEnabled {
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
	if !replaces {
		return 0, nil
	}
	return f.revokeOtherAccess(userID, keep), nil
}

func (f *fakeRepo) DisableOwnerPassword(ctx context.Context, userID string, on SignInSupport, keep KeptAccess) (int, error) {
	left := f.signInMethods(userID, on)
	left.password = false
	if !left.signsIn() {
		return 0, ErrLastLoginMethod
	}
	return f.SetOwnerPasswordFallback(ctx, userID, "", keep)
}

func (f *fakeRepo) ReserveFactorAttempt(_ context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (bool, time.Duration, error) {
	f.factorMu.Lock()
	defer f.factorMu.Unlock()
	if f.factorAttempts == nil {
		f.factorAttempts = make(map[string]fakeFactorAttempt)
	}
	cutoff := now.Add(-window)
	rec, ok := f.factorAttempts[bucketKey]
	if !ok || !rec.windowStart.After(cutoff) || rec.windowStart.After(now.Add(factorClockTolerance)) {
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

func (f *fakeRepo) FactorAttemptWait(_ context.Context, bucketKey string, now time.Time, window time.Duration, maxAttempts int) (time.Duration, error) {
	f.factorMu.Lock()
	defer f.factorMu.Unlock()
	rec := f.factorAttempts[bucketKey]
	if rec.attempts < maxAttempts || !rec.windowStart.After(now.Add(-window)) || rec.windowStart.After(now.Add(factorClockTolerance)) {
		return 0, nil
	}
	return max(rec.windowStart.Add(window).Sub(now), time.Second), nil
}

func (f *fakeRepo) ClearOTPFailures(_ context.Context, userID string) error {
	for key := range f.otpBudget {
		if strings.HasPrefix(key, userID+"|") {
			delete(f.otpBudget, key)
		}
	}
	return nil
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

func (f *fakeRepo) ClearFactorAttempts(_ context.Context, bucketPrefix string) ([]string, error) {
	f.factorMu.Lock()
	defer f.factorMu.Unlock()
	var cleared []string
	for key := range f.factorAttempts {
		if strings.HasPrefix(key, bucketPrefix) {
			delete(f.factorAttempts, key)
			cleared = append(cleared, key)
		}
	}
	return cleared, nil
}

func (f *fakeRepo) UpsertTrustedDevice(_ context.Context, userID, deviceID, sessionHash string, now, expiresAt time.Time, maxActive int) error {
	if maxActive <= 0 {
		return errors.New("maxActive must be positive")
	}
	if s := f.sessions[sessionHash]; s == nil || s.userID != userID || s.revoked {
		return ErrNotFound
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

func (f *fakeRepo) RequestRetire(_ context.Context, n, owner string, del, protected bool) (RetireState, error) {
	rec, ok := f.byName[n]
	if !ok || rec.OwnerID != owner || rec.Protected != protected {
		return RetireState{}, ErrConflict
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

func (f *fakeRepo) IsUsernameBlacklisted(_ context.Context, mcUUID string) (bool, error) {
	return f.blacklist[mcUUID], nil
}

func (f *fakeRepo) ListPlayerBlacklist(context.Context) ([]BlacklistEntry, error) {
	entries := []BlacklistEntry{}
	for id := range f.blacklist {
		entries = append(entries, BlacklistEntry{MCUUID: id})
	}
	return entries, nil
}

func (f *fakeRepo) AddPlayerBlacklist(_ context.Context, e BlacklistEntry) (bool, error) {
	if f.blacklist[e.MCUUID] {
		return false, nil
	}
	f.blacklist[e.MCUUID] = true
	return true, nil
}

func (f *fakeRepo) RemovePlayerBlacklist(_ context.Context, mcUUID string) error {
	if !f.blacklist[mcUUID] {
		return ErrNotFound
	}
	delete(f.blacklist, mcUUID)
	return nil
}

func (f *fakeRepo) ThirdPartyName(_ context.Context, mcUUID, profileName, sourcesRevision string) (string, error) {
	if n, ok := f.thirdPartyNames[mcUUID]; ok && n[0] == profileName && n[2] == sourcesRevision {
		return n[1], nil
	}
	return "", ErrNotFound
}

func (f *fakeRepo) HoldsThirdPartyName(_ context.Context, mcUUID, gameName string) (bool, error) {
	n, ok := f.thirdPartyNames[mcUUID]
	return ok && strings.EqualFold(n[1], gameName), nil
}

func (f *fakeRepo) SaveThirdPartyName(_ context.Context, mcUUID, profileName, gameName, sourcesRevision string) error {
	for id, n := range f.thirdPartyNames {
		if id != mcUUID && strings.EqualFold(n[1], gameName) {
			return ErrConflict
		}
	}
	f.thirdPartyNames[mcUUID] = [3]string{profileName, gameName, sourcesRevision}
	return nil
}

func (f *fakeRepo) ClaimServer(_ context.Context, n, u string) (bool, error) {
	if rec, exists := f.byName[n]; exists && rec.Protected {
		return false, errServerProtected
	}
	ok, present := f.claimOK[n]
	if !present {
		return false, ErrNotFound
	}
	if ok && f.claimQuotaRefuse[n] {
		return false, ErrQuotaExceeded // mirrors the atomic gate losing the race
	}
	if ok {
		delete(f.collaborators, n)
	}
	return ok, nil
}

func (f *fakeRepo) AssignPreview(_ context.Context, name, _ string, _ ResourceSpec) (string, []QuotaExcess, error) {
	return f.owners[name].OwnerID, f.assignOver, f.assignErr
}

func (f *fakeRepo) AssignServer(ctx context.Context, name, userID string, expectedOwner *string, res ResourceSpec, allowOver bool) (string, []QuotaExcess, error) {
	previous, over, err := f.AssignPreview(ctx, name, userID, res)
	switch {
	case err != nil:
		return previous, nil, err
	case expectedOwner != nil && *expectedOwner != previous:
		return previous, nil, ErrConflict
	case len(over) > 0 && !allowOver:
		return previous, over, ErrQuotaExceeded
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

func (f *fakeRepo) RecordJoin(_ context.Context, n, uuid, _ string) error {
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

func (f *fakeRepo) SetServerTags(_ context.Context, name string, tags, base []string) error {
	rec, ok := f.byName[name]
	if !ok {
		return ErrNotFound
	}
	if base != nil && !slices.Equal(base, rec.Tags) {
		return ErrConflict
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
	if e.Action == "backup.create" {
		if f.backupRequested == nil {
			f.backupRequested = map[string]time.Time{}
		}
		f.backupRequested[e.ServerName] = time.Now()
	}
	return nil
}

func (f *fakeRepo) AuditOnce(ctx context.Context, e AuditEntry) error { return f.Audit(ctx, e) }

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
		if strings.HasPrefix(e.Action, "auth.") && strings.HasSuffix(e.Action, ".failed") || e.Action == "auth.passkey_clone_rejected" || e.Action == "auth.passkey_uv_rejected" {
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

func (f *fakeRepo) BackupRecordedSince(_ context.Context, serverName string, since time.Time) (bool, error) {
	return slices.ContainsFunc(f.backups, func(b fakeBackup) bool {
		return b.view.ServerName == serverName && b.view.Reason == "manual" && !b.view.CreatedAt.Before(since)
	}), nil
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
			return rec.OwnerID != "" && b.view.FormerOwner == rec.OwnerID && !b.view.CreatedAt.Before(rec.HeldSince)
		}
		if b.view.FormerOwner != userID {
			return false
		}
		return rec == nil || !rec.Protected || rec.OwnerID == userID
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

func (f *fakeRepo) SetServerProtected(_ context.Context, name string, protected bool, _ string) (bool, error) {
	f.collabMu.Lock()
	defer f.collabMu.Unlock()
	rec, ok := f.byName[name]
	if !ok {
		return false, ErrNotFound
	}
	rec.Protected = protected
	if o, ok := f.owners[name]; ok {
		o.Protected = protected
		f.owners[name] = o
	}
	return false, nil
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

func (f *fakeRepo) CollaboratorCandidates(_ context.Context, server, query string, limit int) ([]CollaboratorCandidate, error) {
	if limit <= 0 {
		limit = 100
	}
	f.collabMu.RLock()
	seen := map[string]bool{}
	for uid := range f.collaborators[server] {
		seen[uid] = true
	}
	if rec := f.byName[server]; rec != nil {
		seen[rec.OwnerID] = true
	}
	f.collabMu.RUnlock()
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
	needle := strings.ToLower(query)
	out = slices.DeleteFunc(out, func(c CollaboratorCandidate) bool {
		return !strings.Contains(strings.ToLower(c.Username), needle) && !strings.Contains(strings.ToLower(c.Email), needle)
	})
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

func (f *fakeRepo) ModTags(context.Context) ([]map[string][]string, error) { return nil, nil }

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

func (f *fakeRepo) UpsertServerCollaborator(_ context.Context, name, ownerID, userID, role, grantedBy string) (*CollaboratorRecord, error) {
	f.collabMu.Lock()
	defer f.collabMu.Unlock()
	server, ok := f.byName[name]
	if !ok {
		return nil, ErrNotFound
	}
	if server.OwnerID != ownerID {
		return nil, ErrConflict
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

func (f *fakeRepo) ChangeCollaboratorRole(ctx context.Context, name, ownerID, userID, from, role, grantedBy string) (*CollaboratorRecord, error) {
	f.collabMu.RLock()
	current := f.collaborators[name][userID]
	f.collabMu.RUnlock()
	if current == "" || (current != from && current != role) {
		return nil, ErrCollaboratorChanged
	}
	return f.UpsertServerCollaborator(ctx, name, ownerID, userID, role, grantedBy)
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

func (f *fakeRepo) HoldBackup(ctx context.Context, id string, _ time.Time) error {
	_, err := f.BackupByID(ctx, id)
	return err
}

func (f *fakeRepo) LatestWorldCopy(_ context.Context, serverName string) (*BackupRecord, error) {
	rec := f.byName[serverName]
	if rec == nil {
		return nil, ErrNotFound
	}
	return f.latestBackup(serverName, &rec.OwnerID)
}

func (f *fakeRepo) WorldCopyForRebuild(ctx context.Context, serverName string) (*BackupRecord, error) {
	all := f.backups
	defer func() { f.backups = all }()
	f.backups = slices.DeleteFunc(slices.Clone(all), func(b fakeBackup) bool { return b.sinceRebuild })
	return f.LatestWorldCopy(ctx, serverName)
}

func (f *fakeRepo) WorldChangedAt(_ context.Context, name string) (time.Time, error) {
	return f.worldChanged[name], nil
}

func (f *fakeRepo) RecordRestore(_ context.Context, serverName, backupRef string, _ time.Time) error {
	f.restored = append(f.restored, serverName+"<-"+backupRef)
	return nil
}

func (f *fakeRepo) RestoredSinceRebuild(_ context.Context, name string) (string, error) {
	return f.restoredSinceRebuild[name], nil
}

func (f *fakeRepo) UsedSince(_ context.Context, name string, since time.Time) (bool, error) {
	return f.worldChanged[name].After(since), nil
}

func (f *fakeRepo) MarkBackupsCorrupt(context.Context, []string) error { return nil }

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
				SizeBytes: b.view.SizeBytes, Corrupt: b.view.Corrupt, SHA256: b.sha256, CreatedAt: b.view.CreatedAt,
				Guarded: b.guarded,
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

func (f *fakeRepo) SetArchivePolicy(ctx context.Context, change SettingChange, _ map[string]time.Duration) error {
	return f.CompareAndSetSettings(ctx, change)
}

func (f *fakeRepo) UserByUsername(_ context.Context, username string) (*StaffUser, error) {
	if u, ok := f.staff[username]; ok {
		cp := *u
		return &cp, nil
	}
	for name, u := range f.staff {
		if strings.EqualFold(name, username) {
			cp := *u
			return &cp, nil
		}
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
	if existing, ok := f.staff[username]; ok {
		id, email = existing.ID, cmp.Or(email, existing.Email)
	}
	f.staff[username] = &StaffUser{
		ID: id, Username: username, Email: email, Role: "admin",
	}
	f.revokeUserAccess(id)
	return nil
}

func (f *fakeRepo) revokeUserAccess(userID string) {
	f.revokeOtherAccess(userID, KeptAccess{})
}

// revokeOtherAccess returns the number of ended sessions.
func (f *fakeRepo) revokeOtherAccess(userID string, keep KeptAccess) int {
	f.dropSetupTokens(userID)
	ended := 0
	for hash, s := range f.sessions {
		if s.userID == userID && hash != keep.SessionHash && !s.revoked {
			s.revoked = true
			ended++
		}
	}
	for i := range f.apiTokens {
		if f.apiTokens[i].UserID == userID {
			f.apiTokens[i].revoked = true
		}
	}
	f.deviceMu.Lock()
	defer f.deviceMu.Unlock()
	f.revokeTrustedDevicesLocked(userID, keep.DeviceID)
	return ended
}

func (f *fakeRepo) dropSetupTokens(userID string) {
	for hash, st := range f.setupTokens {
		if st.UserID == userID {
			delete(f.setupTokens, hash)
		}
	}
}

func (f *fakeRepo) SignInConfigured(context.Context) (bool, error) { return len(f.staff) > 0, nil }

func (f *fakeRepo) CreateSession(_ context.Context, ns NewSession) error {
	if f.seededDead(ns.UserID) || !f.holdsCredential(ns.UserID, ns.Checked) {
		return ErrNotFound
	}
	f.sessions[ns.TokenHash] = &fakeSession{
		userID: ns.UserID, expiresAt: ns.ExpiresAt, createdAt: ns.CreatedAt, lastSeen: ns.CreatedAt,
		userAgent: ns.UserAgent, clientIP: ns.ClientIP,
	}
	return nil
}

func (f *fakeRepo) holdsCredential(userID string, c SignInCredential) bool {
	switch {
	case c.OwnerPasswordHash != "":
		return f.ownerPasswords[userID] == c.OwnerPasswordHash
	case len(c.TOTPSecretEnc) > 0:
		rec := f.totps[userID]
		return !rec.Pending && bytes.Equal(rec.SecretEnc, c.TOTPSecretEnc)
	case c.PasskeyID != "":
		for _, cred := range f.passkeyCreds {
			if cred.UserID == userID && cred.CredentialID == c.PasskeyID {
				return true
			}
		}
		return false
	case c.Email != "":
		u, err := f.UserByID(context.Background(), userID)
		return err == nil && strings.EqualFold(u.Email, c.Email)
	default:
		return true
	}
}

type fakeAPIToken struct {
	APIToken
	hash    string
	revoked bool
}

func (t *fakeAPIToken) live(now time.Time) bool {
	return !t.revoked && (t.ExpiresAt == nil || t.ExpiresAt.After(now))
}

func (f *fakeRepo) CreateAPIToken(_ context.Context, t *APIToken, hash, sessionHash string, limit int, now time.Time) error {
	s := f.sessions[sessionHash]
	if s == nil || s.userID != t.UserID {
		return ErrNotFound
	}
	if _, live := f.liveSession(s, now); !live {
		return ErrNotFound
	}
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
			f.apiTokens[i].LastUsedAt = new(now)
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
		EmailVerified: u.EmailVerified, LastSeenAt: s.lastSeenAt(now),
	}, nil
}

func (f *fakeRepo) TouchSession(_ context.Context, tokenHash string, now, expiresAt time.Time) error {
	if f.failTouchSession != nil {
		return f.failTouchSession
	}
	if s, ok := f.sessions[tokenHash]; ok && s.lastSeen.Before(now) && !s.revoked && s.expiresAt.After(now) {
		s.lastSeen = now
		if expiresAt.After(s.expiresAt) {
			s.expiresAt = expiresAt
		}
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

func (f *fakeRepo) RevokeOtherUserSessions(_ context.Context, userID string, keep KeptAccess) (int, error) {
	if f.failRevokeOthers != nil {
		return 0, f.failRevokeOthers
	}
	return f.revokeOtherAccess(userID, keep), nil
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
	return f.CompareAndSetSettings(ctx, SettingChange{Key: key, Expected: expected, Value: value})
}

func (f *fakeRepo) CompareAndSetSettings(_ context.Context, changes ...SettingChange) error {
	for _, c := range changes {
		current, exists := f.settings[c.Key]
		if (c.Expected == nil && exists) || (c.Expected != nil && (!exists || string(current) != string(c.Expected))) {
			return ErrConflict
		}
	}
	for _, c := range changes {
		f.settings[c.Key] = c.Value
	}
	return nil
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
		if strings.EqualFold(su.view.Username, input.Username) {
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
				if other.view.ID != userID && strings.EqualFold(other.view.Username, *patch.Username) {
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
				f.revokeUserAccess(userID)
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

func (f *fakeRepo) DeleteUser(ctx context.Context, userID, _ string, takeDown func(context.Context, string) error) error {
	for i, su := range f.seededUsers {
		if su.view.ID == userID {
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
			f.revokeUserAccess(userID)
			for name, record := range f.byName {
				if record.OwnerID == userID {
					_ = takeDown(ctx, name)
				}
			}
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
		if (!isManager && record.OwnerID != ownerID) || f.deletedIDs[ownerID] {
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
				f.revokeUserAccess(userID)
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

func (f *fakeRepo) RedeemMigration(_ context.Context, targetUserID, codeHash string, now time.Time) (*RedeemedMigration, error) {
	var mig *fakeMigration
	for _, m := range f.migrations {
		if m.codeHash == codeHash && m.targetUserID == targetUserID &&
			m.state == "code_issued" && m.codeExpiresAt.After(now) {
			mig = m
			break
		}
	}
	if mig == nil {
		return nil, ErrLinkCodeInvalid
	}
	if f.migrateQuotaRefuse[targetUserID] {
		for _, rec := range f.byName {
			if rec.OwnerID == mig.sourceUserID {
				return nil, ErrQuotaExceeded // before anything moves, as the real gate
			}
		}
	}
	redeemed := &RedeemedMigration{SourceUserID: mig.sourceUserID}
	moved := []string{}
	for name, rec := range f.byName {
		if rec.OwnerID == mig.sourceUserID {
			rec.OwnerID = targetUserID
			moved = append(moved, name)
		}
	}
	sort.Strings(moved) // deterministic for assertions
	for i, su := range f.seededUsers {
		if su.view.ID == mig.sourceUserID {
			if su.view.EmailVerified {
				redeemed.SourceEmail = su.view.Email
			}
			f.seededUsers[i].view.Disabled = true
			f.seededUsers[i].view.EmailVerified = false
			f.seededUsers[i].detail.Disabled = true
			f.seededUsers[i].detail.EmailVerified = false
			t := now
			f.seededUsers[i].detail.DeletedAt = &t
		}
	}
	mig.state = "redeemed"
	mig.redeemedAt = now
	redeemed.Servers = moved
	return redeemed, nil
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
	if !f.userLive(userID) {
		return nil, ErrNotFound
	}
	v := &QuotaView{UserID: userID}
	if qv, ok := f.fakeQuotas[userID]; ok {
		v.Custom = true
		v.MaxServers = qv.MaxServers
		v.MaxCPUMilli = qv.MaxCPUMilli
		v.MaxMemoryMB = qv.MaxMemoryMB
		v.MaxStorageGB = qv.MaxStorageGB
	}
	v.Revision = revisionOf(v)
	return v, nil
}

func (f *fakeRepo) ClearQuotas(ctx context.Context, userID, revision string) (*QuotaView, error) {
	stored, err := f.GetQuotas(ctx, userID)
	if err != nil {
		return nil, err
	}
	if revision != "" && revision != stored.Revision {
		return nil, ErrConflict
	}
	delete(f.fakeQuotas, userID)
	return f.GetQuotas(ctx, userID)
}

func (f *fakeRepo) SetQuotas(ctx context.Context, userID string, qi QuotaInput, _ string) (*QuotaView, error) {
	stored, err := f.GetQuotas(ctx, userID)
	if err != nil {
		return nil, err
	}
	if qi.Revision != "" && qi.Revision != stored.Revision {
		return nil, ErrConflict
	}
	if f.fakeQuotas == nil {
		f.fakeQuotas = map[string]*QuotaView{}
	}
	f.fakeQuotas[userID] = &QuotaView{UserID: userID, Custom: true, MaxServers: qi.MaxServers,
		MaxCPUMilli: qi.MaxCPUMilli, MaxMemoryMB: qi.MaxMemoryMB, MaxStorageGB: qi.MaxStorageGB}
	return f.GetQuotas(ctx, userID)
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
	f.revokeUserAccess(userID)
	return nil
}

func (f *fakeRepo) SavePlayerName(context.Context, string, string) error { return nil }

func (f *fakeRepo) SavePlayerProfile(_ context.Context, mcUUID, _, skinURL string) error {
	f.skins[mcUUID] = skinURL
	return nil
}

func (f *fakeRepo) PlayerSkin(_ context.Context, mcUUID string) (string, error) {
	skinURL, ok := f.skins[mcUUID]
	if !ok {
		return "", ErrNotFound
	}
	return skinURL, nil
}

func (f *fakeRepo) PlayersByName(context.Context, []string) (map[string]string, error) {
	return map[string]string{}, nil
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
		out = append(out, LinkedAccount{MCUUID: mcUUID, AuthSource: src, VerifiedAt: time.Now().UTC(),
			Confirmed: !f.linkUnconfirmed[mcUUID]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MCUUID < out[j].MCUUID })
	return out, nil
}

func (f *fakeRepo) UnlinkOwnAccount(_ context.Context, userID, mcUUID string, on SignInSupport, keep KeptAccess) (int, error) {
	if f.links[mcUUID] != userID {
		return 0, ErrNotFound
	}
	totalLinks := 0
	for _, uid := range f.links {
		if uid == userID {
			totalLinks++
		}
	}
	m := f.signInMethods(userID, on)
	totpStays := m.totp && m.username != mcUUID
	if !staffRole(m.role) && totalLinks == 1 && !m.email && m.passkeys == 0 && !totpStays {
		return 0, ErrLastLoginMethod
	}
	delete(f.links, mcUUID)
	delete(f.linkAuthSource, mcUUID)
	delete(f.linkUnconfirmed, mcUUID)
	if totalLinks == 1 {
		delete(f.linked, userID)
	}
	if u, ok := f.staff[mcUUID]; ok && u.ID == userID {
		delete(f.staff, mcUUID)
		u.Username = "unlinked-" + u.ID
		f.staff[u.Username] = u
	}
	return f.revokeOtherAccess(userID, keep), nil
}

func (f *fakeRepo) UnlinkAccount(_ context.Context, userID, mcUUID string) error {
	if f.links[mcUUID] != userID {
		return ErrNotFound
	}
	delete(f.links, mcUUID)
	delete(f.linkAuthSource, mcUUID)
	delete(f.linkUnconfirmed, mcUUID)
	if u, ok := f.staff[mcUUID]; ok && u.ID == userID {
		delete(f.staff, mcUUID)
		u.Username = "unlinked-" + u.ID
		f.staff[u.Username] = u
	}
	return nil
}

func (f *fakeRepo) LinkAccount(_ context.Context, userID, mcUUID, authSource string) error {
	if !f.userLive(userID) {
		return ErrNotFound
	}
	if existing, ok := f.links[mcUUID]; ok && existing != userID {
		return ErrConflict
	}
	if f.links[mcUUID] != userID {
		f.linkUnconfirmed[mcUUID] = true
	}
	f.links[mcUUID] = userID
	f.linkAuthSource[mcUUID] = authSource
	f.linked[userID] = true
	return nil
}

func (f *fakeRepo) LinkStaffAccount(ctx context.Context, userID, mcUUID, authSource string) error {
	u, err := f.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if !staffRole(u.Role) || f.seededDead(userID) {
		return ErrNotFound
	}
	return f.LinkAccount(ctx, userID, mcUUID, authSource)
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

func (f *fakeRepo) ConsumeLoginEmailOTP(_ context.Context, userID, purpose, deviceID, codeHash string, now time.Time) error {
	var live, open []*fakeEmailOTP
	matched := false
	for _, o := range f.otps {
		if o.userID != userID || o.purpose != purpose || o.consumed || !o.expiresAt.After(now) {
			continue
		}
		live = append(live, o)
		if deviceID != "" || o.attempts < otpMaxAttempts {
			open = append(open, o)
			matched = matched || o.codeHash == codeHash
		}
	}
	if len(live) == 0 {
		return ErrOTPInvalid
	}
	if until, _ := f.OTPLockedUntil(context.Background(), userID, purpose, deviceID, now); !until.IsZero() {
		return &OTPAccountLockedError{Until: until}
	}
	if len(open) == 0 {
		return ErrOTPLocked
	}
	if !matched {
		return f.chargeOTP(open, userID, otpBudgetKey(purpose, deviceID), now) // a typo costs an attempt but consumes nothing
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
		ExpiresAt: r.expiresAt, CreatedAt: r.createdAt, Status: opLoginStatus(r.status), Consumed: r.consumed,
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
			Email: r.email, ExpiresAt: r.expiresAt, Status: opLoginStatusPending, CreatedAt: r.createdAt,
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

func (f *fakeRepo) CreateSetupToken(_ context.Context, tokenHash, userID string, expiresAt time.Time) error {
	f.dropSetupTokens(userID)
	f.setupTokens[tokenHash] = fakeSetupToken{TokenHash: tokenHash, UserID: userID, ExpiresAt: expiresAt}
	return nil
}

func (f *fakeRepo) SetupTokenUser(ctx context.Context, tokenHash string, now time.Time) (*StaffUser, error) {
	tok, ok := f.setupTokens[tokenHash]
	if !ok || !tok.ConsumedAt.IsZero() || !tok.ExpiresAt.After(now) {
		return nil, ErrNotFound
	}
	return f.UserByID(ctx, tok.UserID)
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
	closedGames   []string // servers whose game port the last OpenGamePorts left closed to programs
	startupSpecs  map[string]v1alpha1.MinecraftServerSpec
	startupReads  []string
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
	started       []string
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

func (c *fakeCluster) PublicIP() string { return "" }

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

func (c *fakeCluster) NotePanelUse(context.Context, string, time.Time) error { return nil }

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

func (c *fakeCluster) OpenGamePorts(_ context.Context, except []string) error {
	c.closedGames = except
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
	if s == v1alpha1.DesiredRunning {
		c.started = append(c.started, n)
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

func (c *fakeCluster) AnnounceRestart(ctx context.Context, n string) error {
	return c.RetryStart(ctx, n)
}

func (c *fakeCluster) CancelRestart(context.Context, string) error {
	return nil
}

func (c *fakeCluster) CancelStop(ctx context.Context, n string) error {
	return c.SetDesiredState(ctx, n, v1alpha1.DesiredRunning)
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

func (c *fakeCluster) AcquireMaintenance(_ context.Context, n, kind string) (string, error) {
	if err := c.maintErr[n]; err != nil {
		return "", err
	}
	c.acquired = append(c.acquired, n+":"+kind)
	return kind, nil
}

func (c *fakeCluster) ReleaseMaintenance(_ context.Context, n, _ string) error {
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
	if p.StartTimeoutSeconds != nil {
		info.StartTimeoutSeconds = *p.StartTimeoutSeconds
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
		FactorSecretKey:         bytes.Repeat([]byte{7}, 32),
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
	return w
}

var jsonHeader = map[string]string{"Content-Type": "application/json"}

func decodeErr(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var raw map[string]map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("error body not JSON: %v (%s)", err, w.Body.String())
	}
	return raw["error"]["code"]
}

// claimCluster holds the survival server a claim test claims: 2 CPUs, 4Gi of memory and a 10Gi world.
func claimCluster() *fakeCluster {
	cl := newFakeCluster()
	cl.byName["survival"] = &ServerInfo{Name: "survival", StorageSize: "10Gi", Resources: corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi")},
	}}
	return cl
}
