package main

import (
	"context"

	tea "charm.land/bubbletea/v2"
)

type sizeable interface {
	setSize(width, height int)
}

type ownerResultMsg struct {
	username      string
	setupTokenURL string
	mode          breakGlassMode
	accountable   string
	auditWarning  string
	isOperator    bool // true when an Operator was added rather than the Owner provisioned
	err           error
}

type rootModel struct {
	ctx    context.Context
	screen tea.Model

	width  int
	height int

	result breakGlassResult
	err    error

	store       ownerStore
	osUser      string
	namespace   string // minecraft workload namespace (cfg.K8s.Namespace); target of the halt op
	adminExists bool
	recovery    recoveryConfig // how the account operations mail a recovery code

	onKey func() // called on every key press
}

type consoleIdleMsg struct{}

func newRootModel(ctx context.Context, store ownerStore, namespace, osUser string, adminExists bool, recovery recoveryConfig) *rootModel {
	rm := &rootModel{
		ctx:         ctx,
		store:       store,
		osUser:      osUser,
		namespace:   namespace,
		adminExists: adminExists,
		recovery:    recovery,
		result:      breakGlassResult{osUser: osUser},
	}
	if adminExists {
		rm.screen = newMenuModel()
	} else {
		// A fresh machine can only bootstrap the first Owner.
		rm.screen = newOwnerModel(ctx, store, osUser, adminExists).withRecovery(recovery)
	}
	return rm
}

func (m *rootModel) Init() tea.Cmd {
	return m.screen.Init()
}

func (m *rootModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		m.onKey()
	case consoleIdleMsg:
		m.err = errConsoleIdle
		return m, tea.Quit
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.pushSize()
		return m, nil
	case menuChoiceMsg:
		return m.handleMenuChoice(msg)
	case pickResultMsg[haltOutcome]:
		return m.handleHaltResult(msg)
	case pickResultMsg[backupNowOutcome]:
		return m.handleBackupResult(msg)
	case ownerResultMsg:
		return m.handleOwnerResult(msg)
	}
	newScreen, cmd := m.screen.Update(msg)
	if newScreen != nil && newScreen != m.screen {
		adopted, initCmd := m.adopt(newScreen)
		return adopted, tea.Batch(cmd, initCmd)
	}
	return m, cmd
}

func (m *rootModel) handleMenuChoice(msg menuChoiceMsg) (tea.Model, tea.Cmd) {
	switch msg.op {
	case bgAddOperator:
		return m.adopt(newOperatorModel(m.ctx, m.store, m.osUser).withRecovery(m.recovery))
	case bgHaltServer:
		return m.adopt(newHaltModel(m.ctx, m.store, m.namespace, m.osUser))
	case bgSyncBackup:
		return m.adopt(newBackupModel(m.ctx, m.namespace, m.osUser))
	default:
		return m.adopt(newOwnerModel(m.ctx, m.store, m.osUser, m.adminExists).withRecovery(m.recovery))
	}
}

func (m *rootModel) handleHaltResult(msg pickResultMsg[haltOutcome]) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.err = msg.err
		return m, tea.Quit
	}
	if msg.done {
		m.result.halted = true
		m.result.haltServer = msg.outcome.name
		m.result.haltNamespace = msg.outcome.namespace
		m.result.haltAlreadyStopped = msg.outcome.alreadyStopped
		m.result.haltSystemServer = msg.outcome.system
		m.result.haltWakes = msg.outcome.wakes
		if msg.outcome.auditErr != nil {
			m.result.haltAuditWarning = msg.outcome.auditErr.Error()
		}
		if msg.outcome.scheduleErr != nil {
			m.result.haltScheduleWarning = msg.outcome.scheduleErr.Error()
		}
	}
	return m, tea.Quit
}

func (m *rootModel) handleBackupResult(msg pickResultMsg[backupNowOutcome]) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.err = msg.err
		return m, tea.Quit
	}
	if msg.done {
		m.result.backedUp = true
		m.result.backupServer = msg.outcome.name
		m.result.backupStatus = msg.outcome.status
	}
	return m, tea.Quit
}

func (m *rootModel) handleOwnerResult(msg ownerResultMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		m.err = msg.err
		return m, tea.Quit
	}
	m.result.provisioned = true
	m.result.isOperator = msg.isOperator
	m.result.username = msg.username
	m.result.setupTokenURL = msg.setupTokenURL
	m.result.mode = msg.mode
	m.result.accountable = msg.accountable
	m.result.auditWarning = msg.auditWarning
	return m, tea.Quit
}

// adopt sizes each replacement screen before its first render.
func (m *rootModel) adopt(s tea.Model) (tea.Model, tea.Cmd) {
	m.screen = s
	m.pushSize()
	return m, s.Init()
}

func (m *rootModel) pushSize() {
	if m.height == 0 {
		return
	}
	if s, ok := m.screen.(sizeable); ok {
		// Reserve one row for huh's rendering beyond its height budget.
		s.setSize(m.width, max(m.height-1, 1))
	}
}

func (m *rootModel) View() tea.View {
	v := m.screen.View()
	v.AltScreen = true
	return v
}
