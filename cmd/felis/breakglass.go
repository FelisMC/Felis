package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/store"

	tea "charm.land/bubbletea/v2"
)

// felis break-glass: root-only local recovery console that talks directly to Postgres.

// breakGlassOverrideToken is typed to proceed when no admin was verified by a mailed code.
const breakGlassOverrideToken = "OVERRIDE"

// ownerStore is the repo surface the break-glass and setup consoles need.
type ownerStore interface {
	AdminExists(ctx context.Context) (bool, error)
	UserByUsername(ctx context.Context, username string) (*api.StaffUser, error)
	// OwnerUsername returns the active Owner seat, or "" when none exists.
	OwnerUsername(ctx context.Context) (string, error)
	UpsertOwner(ctx context.Context, id, username, email string) error
	// InsertOperator is insert-only: a taken username returns api.ErrConflict instead of resetting.
	InsertOperator(ctx context.Context, id, username, email string) error
	// CompleteOwnerSetup creates or resumes the first panel login atomically.
	CompleteOwnerSetup(ctx context.Context, newUserID string, now time.Time,
		tokenHash string, tokenExpiresAt time.Time) (userID, username string, err error)
	CreateSetupToken(ctx context.Context, tokenHash, userID string, expiresAt time.Time) error
	SetSetting(ctx context.Context, key string, value []byte) error
	// CallOffRestarts ends the scheduled runs that would start server again, recording detail as their outcome.
	CallOffRestarts(ctx context.Context, server, detail string) error
	// Audit records the break-glass accountability row.
	Audit(ctx context.Context, e api.AuditEntry) error
}

func cmdBreakGlass(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("break-glass", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	osUser := fs.String("os-user", accountableOSUser(), "host account the audit log names; the felis command on the host passes the account that ran sudo")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	// Only host root or an exec into the felis-api pod may open the console.
	if os.Geteuid() != 0 && !inClusterPod() {
		fmt.Fprintln(stderr, "felis break-glass: refused — the break-glass emergency console must run as root (try: sudo felis break-glass)")
		return 1
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis break-glass: %v\n", err)
		return 1
	}

	ctx := context.Background()
	drv, err := store.Open(ctx, cfg.Database.URL)
	if err != nil {
		fmt.Fprintf(stderr, "felis break-glass: open database: %v\n", err)
		return 1
	}
	defer drv.Close()

	repo := api.NewPGRepo(drv.DB())

	// Checked before the alt-screen TUI starts so a database fault prints as a plain error.
	adminExists, err := repo.AdminExists(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "felis break-glass: detect existing admin: %v\n", err)
		return 1
	}

	host := thisNode()
	if os.Getenv("FELIS_CONTROLLER_HA") == "true" {
		// The Pod may run on another controller than the one this command was entered on.
		host = ""
	}
	recovery := recoveryConfig{open: panelFirstRecoveryMailer(func(ctx context.Context) (*mailsettings.Settings, error) {
		raw, err := repo.GetSetting(ctx, mailsettings.Key)
		if errors.Is(err, api.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return mailsettings.Parse(raw)
	}, hostRecoveryMailer(cfg.SMTP, hostSMTPPasswordPath, platform.ControlNamespace())), host: host,
		console: setupPanelURL(cfg, "")}

	res, err := runBreakGlassTUI(newRootModel(ctx, repo, cfg.K8s.Namespace, *osUser, adminExists, recovery))
	if err != nil {
		fmt.Fprintf(stderr, "felis break-glass: %v\n", err)
		return 1
	}
	printBreakGlassSummary(res, recovery.console, stdout)
	return 0
}

func printBreakGlassSummary(res breakGlassResult, panelURL string, stdout io.Writer) {
	if !res.provisioned && !res.halted && !res.backedUp {
		fmt.Fprintln(stdout, "felis break-glass: cancelled — no changes made.")
		return
	}
	// The alt screen vanishes on exit; reprint the outcome and setup URL to the normal screen.
	if res.provisioned {
		reset := !res.isOperator && res.mode != modeBootstrap
		if res.isOperator {
			// Adding an Operator does not enable local auth.
			fmt.Fprintf(stdout, "\nfelis break-glass: Operator account %q provisioned.\n", res.username)
		} else {
			fmt.Fprintf(stdout, "\nfelis break-glass: Owner account %q provisioned; local session sign-in is ENABLED.\n", res.username)
		}
		fmt.Fprintf(stdout, "Recorded as %q (mode: %s, os user: %s).\n", res.accountable, res.mode, res.osUser)
		if res.mode == modeRootOverride {
			fmt.Fprintln(stdout, "No admin was proven by an email code; the audit row records this run as an unverified root override and why.")
		}
		if res.setupTokenURL != "" {
			printHostsEntry(res.setupTokenURL, stdout)
			printPrivateAddress(res.setupTokenURL, stdout)
			next := "add a passkey, an authenticator app or an email"
			if reset {
				next = "set up an authenticator app or a password"
			}
			fmt.Fprintf(stdout, "Open this one-time sign-in link within %d minutes, then %s:\n\n    %s\n\n", int(setupTokenTTL.Minutes()), next, res.setupTokenURL)
		}
		if reset {
			fmt.Fprintln(stdout, "The Owner's password and authenticator app were removed; set them up again after signing in. All sessions, API keys and remembered devices of the Owner were revoked.")
			fmt.Fprintln(stdout, "Passkeys are kept, and an email code cannot sign in while one remains. If the device that holds a passkey is lost,")
			fmt.Fprintln(stdout, "set up an authenticator app or a password first, then delete that passkey on the Account page.")
		}
		if res.auditWarning != "" {
			fmt.Fprintf(stdout, "WARNING: the accountability audit row was NOT written: %s\n", res.auditWarning)
		}
		if panelURL != "" {
			fmt.Fprintf(stdout, "Admin console: %s\n", panelURL)
		}
	}
	if res.halted {
		verb := "is now stopping"
		if res.haltAlreadyStopped {
			verb = "was already stopped"
		}
		fmt.Fprintf(stdout, "\nfelis break-glass: server %q %s (namespace %s).\n", res.haltServer, verb, res.haltNamespace)
		if res.haltSystemServer {
			// A system server has no fallback: stopping it takes the proxy front door down.
			fmt.Fprintf(stdout, "WARNING: %q is a system server — the shared front door is down until it is running again.\n", res.haltServer)
		}
		if res.haltAuditWarning != "" {
			fmt.Fprintf(stdout, "WARNING: the accountability audit row was NOT written: %s\n", res.haltAuditWarning)
		}
		if res.haltScheduleWarning != "" {
			fmt.Fprintf(stdout, "WARNING: a scheduled run in progress may start %q again: %s\n", res.haltServer, res.haltScheduleWarning)
		}
		if res.haltWakes {
			fmt.Fprintln(stdout, haltWakeNote)
		}
		fmt.Fprintln(stdout, "Restart it from the panel, or run:")
		fmt.Fprintf(stdout, "\n    sudo k3s kubectl -n %s patch minecraftserver %s --type merge -p '{\"spec\":{\"desiredState\":\"Running\"}}'\n\n",
			res.haltNamespace, res.haltServer)
	}
	if res.backedUp {
		fmt.Fprintf(stdout, "\nfelis break-glass: backup of %q started (status: %s).\n", res.backupServer, res.backupStatus)
		fmt.Fprintln(stdout, "A one-shot Job writes the archive asynchronously; it appears in the panel's backups list when finished.")
	}
}

// accountableOSUser returns $SUDO_USER, or "root" for a direct root shell; attribution only, the environment can be forged.
func accountableOSUser() string {
	if u := strings.TrimSpace(os.Getenv("SUDO_USER")); u != "" {
		return u
	}
	return "root"
}

// newOwnerID returns 16 random bytes as hex; UpsertOwner keeps the existing id on a username conflict.
func newOwnerID() string { return "usr-" + randid.Hex(16) }

// provisionOwner requires an occupied seat to be named, or the upsert would mint a second owner the panel cannot delete.
func provisionOwner(ctx context.Context, s ownerStore, username, email string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("owner username is required")
	}
	if seat, err := s.OwnerUsername(ctx); err != nil {
		return fmt.Errorf("check the owner seat: %w", err)
	} else if seat != "" && seat != username {
		return &ownerSeatTakenError{seat: seat}
	}
	if err := s.UpsertOwner(ctx, newOwnerID(), username, strings.TrimSpace(email)); err != nil {
		return fmt.Errorf("write owner: %w", err)
	}
	return nil
}

// ownerSeatTakenError matches api.ErrConflict so the TUI re-prompts instead of exiting.
type ownerSeatTakenError struct{ seat string }

func (e *ownerSeatTakenError) Error() string {
	return fmt.Sprintf("an Owner already exists as %q — enter that username to reset the Owner", e.seat)
}

func (e *ownerSeatTakenError) Is(target error) bool { return target == api.ErrConflict }

// provisionOperator inserts a passwordless role=admin account; a taken username returns api.ErrConflict.
func provisionOperator(ctx context.Context, s ownerStore, username, email string) error {
	username = strings.TrimSpace(username)
	if username == "" {
		return errors.New("operator username is required")
	}
	if err := s.InsertOperator(ctx, newOwnerID(), username, strings.TrimSpace(email)); err != nil {
		if errors.Is(err, api.ErrConflict) {
			return fmt.Errorf("operator %q already exists: %w", username, err)
		}
		return fmt.Errorf("write operator: %w", err)
	}
	return nil
}

// enableLocalAuth turns local sign-in on; while off, every session-minting endpoint returns 403 local_auth_disabled.
func enableLocalAuth(ctx context.Context, s ownerStore) error {
	if err := s.SetSetting(ctx, api.LocalAuthEnabledKey, []byte("true")); err != nil {
		return fmt.Errorf("enable local auth: %w", err)
	}
	return nil
}

// breakGlassMode says who answers for a break-glass run: the first Owner's setup, an admin proven by a mailed code, or root alone.
type breakGlassMode string

const (
	modeBootstrap    breakGlassMode = "bootstrap"
	modeRecovery     breakGlassMode = "recovery"
	modeRootOverride breakGlassMode = "root_override"
)

type breakGlassOp struct {
	mode           breakGlassMode
	accountable    string // recorded as the audit actor (verified admin, or OS user)
	osUser         string // $SUDO_USER (or "root"); recorded in the payload
	ownerUsername  string
	ownerEmail     string
	attemptedAdmin string // recovery / override: the admin username the operator typed
	verifiedBy     string // recovery: how the admin was proven (verifiedByEmailOTP)
	codeSentTo     string // recovery: the address the proving code went to
	otpSkipped     string // root_override: why no code proved an admin (otpSkip*)
	otpSkipDetail  string // root_override: what failed, when something did
	consoleURL     string // where the printed sign-in link opens
}

type breakGlassOutcome struct {
	setupTokenURL string // non-empty when setup minted a one-time first-login URL
	ownerUsername string // panel Owner created or resumed by setup
	auditErr      error  // non-nil if the accountability row could not be written
}

// performBreakGlass provisions the Owner, enables local sign-in and audits best-effort: an audit failure surfaces as auditErr, not an error.
func performBreakGlass(ctx context.Context, s ownerStore, op breakGlassOp) (breakGlassOutcome, error) {
	if err := provisionOwner(ctx, s, op.ownerUsername, op.ownerEmail); err != nil {
		return breakGlassOutcome{}, err
	}
	// Audit before enableLocalAuth, which can still fail.
	out := breakGlassOutcome{auditErr: auditBreakGlass(ctx, s, op)}
	link, err := openSignIn(ctx, s, op)
	if err != nil {
		return breakGlassOutcome{}, fmt.Errorf("the Owner account %q was written, but it has no sign-in link yet; run sudo felis break-glass again: %w", op.ownerUsername, err)
	}
	out.setupTokenURL = link
	return out, nil
}

func openSignIn(ctx context.Context, s ownerStore, op breakGlassOp) (string, error) {
	if err := enableLocalAuth(ctx, s); err != nil {
		return "", err
	}
	return mintSignInLink(ctx, s, op.consoleURL, op.ownerUsername)
}

// mintSignInLink replaces the account's earlier setup links with a fresh one on the console.
func mintSignInLink(ctx context.Context, s ownerStore, consoleURL, username string) (string, error) {
	u, err := s.UserByUsername(ctx, strings.TrimSpace(username))
	if err != nil {
		return "", fmt.Errorf("look up %q: %w", username, err)
	}
	raw, hash := newSetupToken()
	if err := s.CreateSetupToken(ctx, hash, u.ID, time.Now().Add(setupTokenTTL)); err != nil {
		return "", fmt.Errorf("mint sign-in link: %w", err)
	}
	return strings.TrimRight(consoleURL, "/") + "/setup#" + url.Values{"token": {raw}}.Encode(), nil
}

const setupTokenTTL = 30 * time.Minute // one-time setup URL lifetime

// newSetupToken returns a 256-bit URL-safe token and its sha-256 hex hash; only the hash is stored.
func newSetupToken() (raw, hash string) {
	var b [32]byte
	rand.Read(b[:])
	raw = base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:])
}

func performSetupOwner(ctx context.Context, s ownerStore, panelURL, osUser string) (breakGlassOutcome, error) {
	base, err := url.Parse(strings.TrimRight(panelURL, "/"))
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return breakGlassOutcome{}, errors.New("a configured HTTPS operator console is required")
	}
	raw, hash := newSetupToken()
	now := time.Now()
	userID, username, err := s.CompleteOwnerSetup(ctx, newOwnerID(), now, hash, now.Add(setupTokenTTL))
	out := breakGlassOutcome{ownerUsername: username}
	if err != nil {
		return out, err
	}
	base.Path = "/setup"
	base.RawQuery = ""
	base.Fragment = url.Values{"token": {raw}}.Encode()
	out.setupTokenURL = base.String()
	blob, _ := json.Marshal(map[string]string{"os_user": osUser, "user_id": userID, "username": username})
	out.auditErr = s.Audit(ctx, api.AuditEntry{
		Actor: osUser, Source: "setup", Action: "setup.owner_login", Payload: blob,
	})
	return out, nil
}

// auditBreakGlass records the accountability row: the actor is the verified admin in recovery, else the OS user.
func auditBreakGlass(ctx context.Context, s ownerStore, op breakGlassOp) error {
	blob, err := json.Marshal(breakGlassPayload(op, "owner"))
	if err != nil {
		return err
	}
	return s.Audit(ctx, api.AuditEntry{
		Actor:   op.accountable,
		Source:  "break-glass",
		Action:  "break_glass." + string(op.mode),
		Payload: blob,
	})
}

// breakGlassPayload is the who/how both account audits carry; verified is true only when a mailed code proved the admin.
func breakGlassPayload(op breakGlassOp, subjectKey string) map[string]any {
	payload := map[string]any{
		"mode":     op.mode,
		subjectKey: op.ownerUsername,
		"os_user":  op.osUser,
		"verified": op.verifiedBy != "",
	}
	if op.attemptedAdmin != "" {
		payload["admin_account"] = op.attemptedAdmin
	}
	if op.verifiedBy != "" {
		payload["verified_by"] = op.verifiedBy
		payload["code_sent_to"] = op.codeSentTo
	}
	if op.otpSkipped != "" {
		payload["otp_skipped"] = op.otpSkipped
		if op.otpSkipDetail != "" {
			payload["otp_skip_detail"] = op.otpSkipDetail
		}
	}
	return payload
}

// performAddOperator inserts an Operator and audits after success; unlike the Owner thread it leaves local_auth_enabled untouched.
func performAddOperator(ctx context.Context, s ownerStore, op breakGlassOp) (breakGlassOutcome, error) {
	if err := provisionOperator(ctx, s, op.ownerUsername, op.ownerEmail); err != nil {
		return breakGlassOutcome{}, err
	}
	out := breakGlassOutcome{auditErr: auditAddOperator(ctx, s, op)}
	link, err := mintSignInLink(ctx, s, op.consoleURL, op.ownerUsername)
	if err != nil {
		return breakGlassOutcome{}, fmt.Errorf("the Operator %q was created, but it has no sign-in link; the Owner can create one in the panel: %w", op.ownerUsername, err)
	}
	out.setupTokenURL = link
	return out, nil
}

func auditAddOperator(ctx context.Context, s ownerStore, op breakGlassOp) error {
	blob, err := json.Marshal(breakGlassPayload(op, "operator"))
	if err != nil {
		return err
	}
	return s.Audit(ctx, api.AuditEntry{
		Actor:   op.accountable,
		Source:  "break-glass",
		Action:  "break_glass.operator_create",
		Payload: blob,
	})
}

// breakGlassResult is the TUI outcome printed after exit; provisioned is false on cancel.
type breakGlassResult struct {
	provisioned   bool
	isOperator    bool // an Operator was added rather than the Owner provisioned
	mode          breakGlassMode
	accountable   string
	osUser        string
	username      string
	setupTokenURL string // non-empty when setup minted a one-time first-login URL
	auditWarning  string

	halted              bool
	haltServer          string
	haltNamespace       string
	haltAlreadyStopped  bool
	haltSystemServer    bool
	haltWakes           bool
	haltAuditWarning    string
	haltScheduleWarning string

	backedUp     bool
	backupServer string
	backupStatus string
}

const breakGlassIdleLimit = 30 * time.Minute

var (
	errConsoleIdle         = errors.New("closed after 30 minutes without a key press; the audit log lists what this run changed")
	errConsoleInterrupted  = errors.New("interrupted while a change was being made. It may have been made completely or in part; run sudo felis break-glass again to finish it, or check the audit log in the panel")
	errOperatorInterrupted = errors.New("interrupted while the Operator account was being created. If the panel lists the account, the Owner can create a sign-in link for it there; otherwise run sudo felis break-glass again")
)

func runBreakGlassTUI(rm *rootModel) (breakGlassResult, error) {
	p := tea.NewProgram(rm)
	quit := time.AfterFunc(breakGlassIdleLimit, func() { p.Send(consoleIdleMsg{}) })
	defer quit.Stop()
	// Writing to a terminal that is gone can block the program, which then never handles the quit message.
	exit := time.AfterFunc(breakGlassIdleLimit+10*time.Second, func() { os.Exit(1) })
	defer exit.Stop()
	rm.onKey = func() {
		quit.Reset(breakGlassIdleLimit)
		exit.Reset(breakGlassIdleLimit + 10*time.Second)
	}
	final, err := p.Run()
	if err != nil {
		return breakGlassResult{}, err
	}
	root, ok := final.(*rootModel)
	if !ok {
		return breakGlassResult{}, errors.New("unexpected final model type")
	}
	if root.err != nil {
		return breakGlassResult{}, root.err
	}
	return root.result, nil
}

func defaultPanelHostname(rootDomain, configured string) string {
	if h := strings.TrimSpace(configured); h != "" {
		return h
	}
	if rootDomain != "" {
		return naming.PanelHostPrefix + rootDomain
	}
	return ""
}

func defaultAdminHostname(rootDomain, configured string) string {
	if h := strings.TrimSpace(configured); h != "" {
		return h
	}
	if rootDomain != "" {
		return naming.AdminHostPrefix + rootDomain
	}
	return ""
}
