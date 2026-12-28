package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"felis.lolicon.best/internal/api"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

type owAuthMsg struct {
	start recoveryStart
	err   error
}

type owProvisionMsg struct {
	outcome breakGlassOutcome
	err     error
}

type owStep int

const (
	owAuth owStep = iota
	owOverride
	owCode // typing the recovery code mailed to the named admin
	owProvision
	owSending
	owProvisioning
	owDone
)

// Use one model for owner and operator operations; zero selects owner provisioning.
type ownerModel struct {
	ctx         context.Context
	store       ownerStore
	osUser      string
	adminExists bool
	operation   bgOperation
	mode        breakGlassMode
	accountable string
	attempt     string
	recovery    recoveryConfig

	// Recovery proof: the admin the typed name resolved to, the code mailed to it, and how the run settled (proven, or the override with its reason).
	admin      *api.StaffUser
	code       *recoveryCode
	codeNote   string // "wrong code" line shown above a rebuilt code form
	verifiedBy string
	codeSentTo string
	skip       string // otpSkip*
	skipDetail string

	sizedForm
	step         owStep
	sp           spinner.Model
	working      string
	provisionErr error // last provision failure routed back to the form (operator name clash)

	// huh-bound form values
	authUser    string
	codeInput   string
	overrideTok string
	ownerUser   string
	ownerEmail  string

	username      string
	setupTokenURL string
	auditWarning  string
}

func newOwnerModel(ctx context.Context, store ownerStore, osUser string, adminExists bool) *ownerModel {
	m := &ownerModel{
		ctx:         ctx,
		store:       store,
		osUser:      osUser,
		adminExists: adminExists,
		sp:          newTUISpinner(),
		ownerUser:   "owner",
	}
	if adminExists {
		m.step = owAuth
		m.form = m.buildAuthForm()
	} else {
		m.mode = modeBootstrap
		m.accountable = osUser
		m.step = owProvision
		m.form = m.buildProvisionForm()
	}
	return m
}

// Adding operators requires administrator authentication and an explicit username.
func newOperatorModel(ctx context.Context, store ownerStore, osUser string) *ownerModel {
	m := &ownerModel{
		ctx:         ctx,
		store:       store,
		osUser:      osUser,
		adminExists: true,
		operation:   bgAddOperator,
		sp:          newTUISpinner(),
	}
	m.step = owAuth
	m.form = m.buildAuthForm()
	return m
}

// withRecovery hands the model the relay its recovery codes go through.
func (m *ownerModel) withRecovery(r recoveryConfig) *ownerModel {
	m.recovery = r
	return m
}

func (m *ownerModel) Init() tea.Cmd { return m.form.Init() }

// subject names the account being provisioned in every on-screen string and the final summary.
func (m *ownerModel) subject() string {
	if m.operation == bgAddOperator {
		return "Operator"
	}
	return "Owner"
}

func (m *ownerModel) isFormStep() bool {
	return m.step == owAuth || m.step == owOverride || m.step == owCode || m.step == owProvision
}

func (m *ownerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case owAuthMsg:
		if msg.err != nil {
			return m, ownerFailCmd(msg.err)
		}
		m.admin = msg.start.admin
		if msg.start.code != nil {
			m.code = msg.start.code
			m.codeNote = ""
			m.step = owCode
			return m, m.show(m.buildCodeForm())
		}
		return m.toOverride(msg.start.skip, msg.start.detail)

	case owProvisionMsg:
		if msg.err != nil {
			// Return username conflicts to the form; other errors terminate recovery.
			if errors.Is(msg.err, api.ErrConflict) {
				m.provisionErr = msg.err
				m.step = owProvision
				return m, m.show(m.buildProvisionForm())
			}
			return m, ownerFailCmd(msg.err)
		}
		m.step = owDone
		m.setupTokenURL = msg.outcome.setupTokenURL
		if msg.outcome.auditErr != nil {
			m.auditWarning = msg.outcome.auditErr.Error()
		}
		return m, nil

	case spinner.TickMsg:
		if m.step != owSending && m.step != owProvisioning {
			return m, nil
		}
		var cmd tea.Cmd
		m.sp, cmd = m.sp.Update(msg)
		return m, cmd

	case tea.KeyPressMsg:
		if handled, model, cmd := m.handleKey(msg); handled {
			return model, cmd
		}
	}

	// Drive the active form.
	if m.isFormStep() {
		state, cmd := m.drive(msg)
		switch state {
		case huh.StateCompleted:
			return m.onFormComplete()
		case huh.StateAborted:
			return m, tea.Quit
		}
		return m, cmd
	}
	return m, nil
}

func (m *ownerModel) handleKey(msg tea.KeyPressMsg) (bool, tea.Model, tea.Cmd) {
	key := msg.String()
	switch m.step {
	case owDone:
		if key == "ctrl+c" || key == "esc" || key == "enter" {
			return true, m, m.ownerResultCmd()
		}
		return true, m, nil
	case owSending:
		if key == "ctrl+c" {
			return true, m, tea.Quit
		}
		return true, m, nil
	case owProvisioning:
		if key != "ctrl+c" {
			return true, m, nil
		}
		if m.operation == bgAddOperator {
			return true, m, ownerFailCmd(errOperatorInterrupted)
		}
		return true, m, ownerFailCmd(errConsoleInterrupted)
	default: // form steps — intercept cancel/back, let huh handle the rest
		switch key {
		case "ctrl+c":
			return true, m, tea.Quit
		case "esc":
			if m.step == owOverride || m.step == owCode {
				// Start over: a code mailed for the old attempt dies with it.
				m.admin, m.code, m.skip, m.skipDetail = nil, nil, "", ""
				m.step = owAuth
				return true, m, m.show(m.buildAuthForm())
			}
			return true, m, tea.Quit
		}
	}
	return false, m, nil
}

func (m *ownerModel) onFormComplete() (tea.Model, tea.Cmd) {
	switch m.step {
	case owAuth:
		m.attempt = strings.TrimSpace(m.authUser)
		m.step = owSending
		m.working = "Sending a recovery code…"
		user, rc, osUser, op := m.authUser, m.recovery, m.osUser, m.operation
		return m, tea.Batch(m.sp.Tick, func() tea.Msg {
			start, err := beginRecovery(m.ctx, m.store, rc, user, osUser, op)
			return owAuthMsg{start: start, err: err}
		})
	case owCode:
		typed := strings.TrimSpace(m.codeInput)
		m.codeInput = ""
		if typed == breakGlassOverrideToken {
			m.skip, m.skipDetail = otpSkipByOperator, ""
			m.code = nil
			return m.proceedAsRoot()
		}
		switch m.code.check(typed, m.recovery.clock()) {
		case codeAccepted:
			m.mode = modeRecovery
			m.accountable = m.admin.Username
			m.verifiedBy = verifiedByEmailOTP
			m.codeSentTo = m.admin.Email
			m.code = nil
			m.step = owProvision
			return m, m.show(m.buildProvisionForm())
		case codeWrong:
			m.codeNote = fmt.Sprintf("That code is wrong. %d attempts left.", m.code.attemptsLeft())
			return m, m.show(m.buildCodeForm())
		case codeExpired:
			return m.toOverride(otpSkipCodeExpired, "")
		default:
			return m.toOverride(otpSkipCodeRejected, fmt.Sprintf("%d wrong codes", recoveryCodeAttempts))
		}
	case owOverride:
		return m.proceedAsRoot()
	case owProvision:
		m.username = strings.TrimSpace(m.ownerUser)
		m.step = owProvisioning
		m.working = "Provisioning " + m.subject() + " account…"
		return m, tea.Batch(m.sp.Tick, m.provisionCmd())
	}
	return m, nil
}

// toOverride records why no code proved an admin and asks for the typed OVERRIDE.
func (m *ownerModel) toOverride(skip, detail string) (tea.Model, tea.Cmd) {
	m.skip, m.skipDetail = skip, detail
	m.code = nil
	m.step = owOverride
	return m, m.show(m.buildOverrideForm())
}

// proceedAsRoot is the typed OVERRIDE: the run goes on as the OS user, unverified.
func (m *ownerModel) proceedAsRoot() (tea.Model, tea.Cmd) {
	m.mode = modeRootOverride
	m.accountable = m.osUser
	m.step = owProvision
	return m, m.show(m.buildProvisionForm())
}

func (m *ownerModel) provisionCmd() tea.Cmd {
	op := breakGlassOp{
		mode:           m.mode,
		accountable:    m.accountable,
		osUser:         m.osUser,
		ownerUsername:  m.username,
		ownerEmail:     m.ownerEmail,
		attemptedAdmin: m.attempt,
		verifiedBy:     m.verifiedBy,
		codeSentTo:     m.codeSentTo,
		otpSkipped:     m.skip,
		otpSkipDetail:  m.skipDetail,
		consoleURL:     m.recovery.console,
	}
	// Adding operators is insert-only; owner recovery upserts and enables local sign-in.
	perform := performBreakGlass
	if m.operation == bgAddOperator {
		perform = performAddOperator
	}
	return func() tea.Msg {
		out, err := perform(m.ctx, m.store, op)
		return owProvisionMsg{outcome: out, err: err}
	}
}

func ownerFailCmd(err error) tea.Cmd {
	return func() tea.Msg { return ownerResultMsg{err: err} }
}

func (m *ownerModel) ownerResultCmd() tea.Cmd {
	return func() tea.Msg {
		return ownerResultMsg{
			username:      m.username,
			setupTokenURL: m.setupTokenURL,
			mode:          m.mode,
			accountable:   m.accountable,
			auditWarning:  m.auditWarning,
			isOperator:    m.operation == bgAddOperator,
		}
	}
}

func (m *ownerModel) buildAuthForm() *huh.Form {
	return newFelisForm(huh.NewGroup(
		huh.NewNote().
			Title("Admin authentication").
			Description("A staff account already exists. Name yours: a one-time code goes to its verified email address."),
		huh.NewInput().
			Title("Admin username").
			Value(&m.authUser).
			Validate(requiredField("admin username")),
	))
}

func (m *ownerModel) buildCodeForm() *huh.Form {
	desc := fmt.Sprintf("A recovery code went to %s, the verified address of %q. It works for %d minutes.\n\n"+
		"No mail? Type %s to go on as OS user %q with root authority; the audit log records that as an unverified override. Esc starts over.",
		maskEmail(m.admin.Email), m.admin.Username, int(recoveryCodeTTL/time.Minute), breakGlassOverrideToken, m.osUser)
	if m.codeNote != "" {
		desc = m.codeNote + "\n\n" + desc
	}
	return newFelisForm(huh.NewGroup(
		huh.NewNote().Title("Email verification").Description(desc),
		huh.NewInput().
			Title("Recovery code").
			Value(&m.codeInput).
			Validate(func(s string) error {
				s = strings.TrimSpace(s)
				if s == breakGlassOverrideToken || isRecoveryCodeShape(s) {
					return nil
				}
				return errors.New("enter the 6-digit code, or " + breakGlassOverrideToken)
			}),
	))
}

func isRecoveryCodeShape(s string) bool {
	if len(s) != 6 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// overrideReason says why no code proved an admin, first line of the override form.
func (m *ownerModel) overrideReason() string {
	switch m.skip {
	case otpSkipUnknownAdmin:
		return fmt.Sprintf("No staff account is named %q.", m.attempt)
	case otpSkipNoVerifiedEmail:
		return fmt.Sprintf("%q has no verified email address, so no recovery code can reach it.", m.admin.Username)
	case otpSkipNoRelay:
		return "No mail relay can send a recovery code: " + m.skipDetail + "."
	case otpSkipSendFailed:
		return "The recovery code could not be sent: " + m.skipDetail + "."
	case otpSkipCodeExpired:
		return "The recovery code expired."
	case otpSkipCodeRejected:
		return fmt.Sprintf("%d wrong codes; that code no longer works.", recoveryCodeAttempts)
	}
	return "No admin was verified."
}

func (m *ownerModel) buildOverrideForm() *huh.Form {
	return newFelisForm(huh.NewGroup(
		huh.NewNote().
			Title("Root override").
			Description(m.overrideReason()+"\n\n"+fmt.Sprintf("Proceed as OS user %q with root authority by typing the confirmation token. The audit log records this run as an unverified root override and the reason above. Esc starts over.", m.osUser)),
		huh.NewInput().
			Title("Type "+breakGlassOverrideToken+" to confirm").
			Value(&m.overrideTok).
			Validate(func(s string) error {
				if s != breakGlassOverrideToken {
					return errors.New("type " + breakGlassOverrideToken + " exactly to proceed")
				}
				return nil
			}),
	))
}

func (m *ownerModel) buildProvisionForm() *huh.Form {
	subject := m.subject() // "Owner" | "Operator"
	lower := strings.ToLower(subject)

	desc := fmt.Sprintf("Create the first Owner — recorded as OS user %q.", m.osUser)
	switch m.mode {
	case modeRecovery:
		desc = fmt.Sprintf("Verified as %q by an email code.", m.accountable)
	case modeRootOverride:
		desc = "Root override — the Owner will be reset."
	}
	emailHint := "optional"
	if m.operation != bgAddOperator && (m.mode == modeRecovery || m.mode == modeRootOverride) {
		desc += "\n\nAn existing Owner loses the password, the authenticator app, all sessions, API keys and remembered devices, and receives a one-time sign-in link. Passkeys are kept."
		emailHint = "leave empty to keep the current address"
	}
	if m.operation == bgAddOperator {
		switch m.mode {
		case modeRecovery:
			desc = fmt.Sprintf("Add an Operator — verified as %q by an email code.", m.accountable)
		case modeRootOverride:
			desc = "Add an Operator (root override)."
		}
	}
	if m.provisionErr != nil {
		// The seat refusal already names the username to enter, so it is shown verbatim.
		note := "That username is already taken — choose a different one."
		var seatErr *ownerSeatTakenError
		if errors.As(m.provisionErr, &seatErr) {
			note = seatErr.Error()
		}
		desc = note + "\n\n" + desc
	}

	// An existing Owner may have an older name that the rule for new accounts refuses.
	checkUsername := requiredField(lower + " username")
	if m.operation == bgAddOperator || m.mode == modeBootstrap {
		checkUsername = func(s string) error { return api.ValidateUsername(strings.TrimSpace(s)) }
	}
	fields := []huh.Field{
		huh.NewNote().Title(subject + " account").Description(desc),
		huh.NewInput().
			Title(subject + " username").
			Value(&m.ownerUser).
			Validate(checkUsername),
		huh.NewInput().
			Title(subject + " email").
			Description(emailHint).
			Placeholder("you@example.com").
			Value(&m.ownerEmail).
			Validate(optionalEmail),
	}
	return newFelisForm(huh.NewGroup(fields...))
}

func optionalEmail(s string) error {
	if s = strings.TrimSpace(s); s == "" || api.LooksLikeEmail(s) {
		return nil
	}
	return errors.New("enter a valid email address, or leave it empty")
}

func requiredField(name string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return errors.New(name + " is required")
		}
		return nil
	}
}

func (m *ownerModel) View() tea.View { return tea.NewView(m.content()) }

func (m *ownerModel) content() string {
	switch m.step {
	case owSending, owProvisioning:
		return tuiBusy(m.sp, m.working)
	case owDone:
		return m.doneView()
	default:
		return m.form.View()
	}
}

func (m *ownerModel) doneView() string {
	var b strings.Builder
	b.WriteString(tuiSuccessBanner(m.subject()+" account is ready.") + "\n\n")

	var box strings.Builder
	box.WriteString(tuiLabel.Render("username  ") + m.username + "\n")
	if m.setupTokenURL != "" {
		box.WriteString("\n" + tuiLabel.Render("setup URL  ") + "\n")
		for _, line := range wrapDisplayURL(m.setupTokenURL, 70) {
			box.WriteString(tuiPassword.Render(line) + "\n")
		}
		box.WriteString("\n")
		box.WriteString(tuiWarn.Render("Press Enter to leave this screen; the link is then printed on one line.\n" +
			fmt.Sprintf("Copy it from there. It works once, within %d minutes.", int(setupTokenTTL.Minutes()))))
	}
	if m.auditWarning != "" {
		box.WriteString("\n\n" + tuiWarn.Render("Audit warning: "+m.auditWarning))
	}
	b.WriteString(tuiCardStyle.Render(box.String()) + "\n\n")
	b.WriteString(tuiAction("enter", "continue"))
	return b.String()
}
