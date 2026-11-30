package main

import (
	"context"
	"strings"

	"felis.lolicon.best/internal/cfsetup"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Size screens after reserving the root step rail.
type sizeable interface {
	setSize(width, height int)
}

// Text-input screens retain horizontal arrows for cursor movement.
type arrowNavigable interface {
	arrowNavOK() bool
}

type connectMethod int

const (
	connectLocal connectMethod = iota
	connectCloudflare
	connectReverseProxy
)

func connectMethodLabel(m connectMethod) string {
	switch m {
	case connectCloudflare:
		return "Cloudflare Tunnel + Access"
	case connectReverseProxy:
		return "Reverse proxy (your own front)"
	default:
		return "Local only (NodePort + self-signed TLS)"
	}
}

type preflightDoneMsg struct{}

type ownerResultMsg struct {
	username      string
	setupTokenURL string
	mode          string
	accountable   string
	auditWarning  string
	isOperator    bool // true when an Operator was added rather than the Owner provisioned
	err           error
}

type connectResultMsg struct {
	method        connectMethod
	panelHostname string
	adminHostname string
	edge          *cfsetup.Result // Cloudflare only
	guide         string          // reverse-proxy only
}

// goBackMsg returns from a connection sub-screen to the chooser.
type goBackMsg struct{}

func goBack() tea.Cmd { return func() tea.Msg { return goBackMsg{} } }

// reconfigureConnectMsg is sent from the re-run status screen to re-enter the
// connection chooser.
type reconfigureConnectMsg struct{}

type reconfigureStorageMsg struct{}

type wizardStage int

const (
	stagePreflight wizardStage = iota
	stageConnect
	stageMail
	stageOwner
	stageSummary
	// Append recovery stages without changing setup rail indices; hide the rail during recovery.
	stageMenu
)

var setupRailSteps = []string{"Bootstrap", "Preflight", "Connection", "Mail", "Panel login", "Done"}

type rootModel struct {
	ctx context.Context

	screen tea.Model
	stage  wizardStage

	reviewing int

	reconfiguringConnect bool
	reconfiguringMail    bool
	returnStage          wizardStage
	returnScreen         tea.Model
	mailDetail           string

	width  int
	height int

	result breakGlassResult
	err    error

	mode        consoleMode
	db          config.DatabaseConfig
	store       ownerStore
	osUser      string
	rootDomain  string
	adminHost   string
	panelHost   string
	accessAud   string
	namespace   string // minecraft workload namespace (cfg.K8s.Namespace); target of the halt op
	adminExists bool
	recovery    recoveryConfig // how the account operations mail a recovery code
	// alertRoute reads where the watchdog's alerts go for the summary; nil
	// leaves those rows out.
	alertRoute func(context.Context) alertRoute
	// localAccess returns the switch back to direct access, or nil when none is needed; nil leaves Local only a no-op.
	localAccess func(context.Context) func(panelHost, adminHost string) error
}

func newRootModel(ctx context.Context, store ownerStore, db config.DatabaseConfig, rootDomain, adminHostname, panelHostname, accessAud, namespace, osUser string, adminExists bool, mode consoleMode) *rootModel {
	rm := &rootModel{
		ctx:         ctx,
		reviewing:   -1,
		db:          db,
		store:       store,
		osUser:      osUser,
		rootDomain:  rootDomain,
		adminHost:   adminHostname,
		panelHost:   panelHostname,
		accessAud:   accessAud,
		namespace:   namespace,
		adminExists: adminExists,
		mode:        mode,
		result: breakGlassResult{
			osUser:        osUser,
			rootDomain:    rootDomain,
			adminHostname: adminHostname,
		},
	}
	if mode == consoleModeBreakGlass {
		if adminExists {
			// A staff account exists, so account operations are peers: open on the menu
			// (provision/reset Owner, or add Operator).
			rm.stage = stageMenu
			rm.screen = newMenuModel()
		} else {
			// Fresh machine: bootstrapping the first Owner is the only operation, so the menu is skipped; offering add Operator here would mint a staff account the login gate still rejects.
			rm.stage = stageOwner
			rm.screen = newOwnerModel(ctx, store, osUser, adminExists)
		}
	} else {
		rm.stage = stagePreflight
		rm.screen = newPreflightModel(db, rootDomain, adminHostname)
	}
	return rm
}

func (m *rootModel) Init() tea.Cmd {
	return m.screen.Init()
}

func (m *rootModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Review owns input; otherwise claim only available horizontal arrows for navigation.
	if key, ok := msg.(tea.KeyMsg); ok {
		if handled, model, cmd := m.handleRailKey(key); handled {
			return model, cmd
		}
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.pushSize()
		return m, nil
	case preflightDoneMsg:
		if m.adminExists {
			return m.startOwnerSetup()
		}
		return m.openConnectChooser()
	case setupReadyMsg:
		m.result.username = msg.username
		return m.showStatus()
	case menuChoiceMsg:
		return m.handleMenuChoice(msg)
	case haltResultMsg:
		return m.handleHaltResult(msg)
	case backupResultMsg:
		return m.handleBackupResult(msg)
	case ownerResultMsg:
		return m.handleOwnerResult(msg)
	case connectResultMsg:
		return m.handleConnectResult(msg)
	case smtpResultMsg:
		return m.handleSMTPResult(msg)
	case reconfigureSMTPMsg:
		m.returnStage, m.returnScreen = 0, nil
		return m.adopt(newSMTPModel(currentSMTPInputs()))
	case reconfigureStorageMsg, storageBackMsg:
		// Upload storage is a summary detour: the chooser opens on the current backend with the non-secret S3 fields filled in.
		method, prefill := currentStorageInputs()
		return m.adopt(newStorageChooserModel(m.rootDomain, method, prefill))
	case storageResultMsg:
		m.result.storageMethod = msg.method
		m.result.storageDetail = msg.detail
		return m.backFromDetour()
	case storageCancelMsg:
		return m.backFromDetour()
	case goBackMsg:
		return m.openConnectChooser()
	case reconfigureConnectMsg:
		m.returnStage, m.returnScreen = 0, nil
		m.reconfiguringConnect = true
		return m.openConnectChooser()
	case connectCancelMsg:
		m.reconfiguringConnect = false
		return m.backFromDetour()
	}

	if m.screen != nil {
		newScreen, cmd := m.screen.Update(msg)
		if newScreen != nil && newScreen != m.screen {
			adopted, initCmd := m.adopt(newScreen)
			return adopted, tea.Batch(cmd, initCmd)
		}
		return m, cmd
	}
	return m, nil
}

func (m *rootModel) handleMenuChoice(msg menuChoiceMsg) (tea.Model, tea.Cmd) {
	// The break-glass menu picked an account operation; build its screen. Both reuse
	// stageOwner (the rail is suppressed in break-glass, so the stage is only a label).
	m.stage = stageOwner
	switch msg.op {
	case bgAddOperator:
		return m.adopt(newOperatorModel(m.ctx, m.store, m.osUser).withRecovery(m.recovery))
	case bgHaltServer:
		return m.adopt(newHaltModel(m.ctx, m.store, m.namespace, m.osUser))
	case bgSyncBackup:
		// The picker lists workload servers (m.namespace); the felis-api-internal
		// Service + service token the peer dials live in the control namespace.
		return m.adopt(newBackupModel(m.ctx, m.namespace, platform.DefaultControlNamespace, m.osUser))
	default:
		return m.adopt(newOwnerModel(m.ctx, m.store, m.osUser, m.adminExists).withRecovery(m.recovery))
	}
}

func (m *rootModel) handleHaltResult(msg haltResultMsg) (tea.Model, tea.Cmd) {
	// Recovery halts terminate the TUI after recording the durable summary.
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
		if msg.outcome.auditErr != nil {
			m.result.haltAuditWarning = msg.outcome.auditErr.Error()
		}
	}
	return m, tea.Quit
}

func (m *rootModel) handleBackupResult(msg backupResultMsg) (tea.Model, tea.Cmd) {
	// Record recovery-backup results before quitting; cancellation and an empty fleet make no change.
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
	if m.mode == consoleModeBreakGlass {
		return m, tea.Quit
	}
	m.adminExists = true
	if m.result.alreadySetUp {
		return m.showStatus()
	}
	return m.showSummary()
}

func (m *rootModel) handleConnectResult(msg connectResultMsg) (tea.Model, tea.Cmd) {
	m.applyConnectResult(msg)
	if !m.reconfiguringConnect {
		m.stage = stageMail
		return m.adopt(newMailStepModel(currentSMTPInputs()))
	}
	m.reconfiguringConnect = false
	if stage, screen, ok := m.takeReturn(); ok {
		switch stage {
		case stageOwner:
			return m.startOwnerSetup()
		case stageSummary:
			if m.result.setupTokenURL != "" {
				return m.startOwnerSetup()
			}
			return m.showSummary()
		default:
			m.stage = stage
			m.screen = screen
			m.reviewing = -1
			m.pushSize()
			return m, nil
		}
	}
	if m.result.setupTokenURL != "" {
		return m.startOwnerSetup()
	}
	return m.showSummary()
}

func (m *rootModel) handleSMTPResult(msg smtpResultMsg) (tea.Model, tea.Cmd) {
	if msg.configured {
		m.mailDetail = msg.detail
	}
	if m.reconfiguringMail {
		m.reconfiguringMail = false
		return m.backFromDetour()
	}
	if m.stage != stageMail {
		return m.backFromDetour()
	}
	m.mailDetail = msg.detail
	if !m.adminExists {
		return m.startOwnerSetup()
	}
	return m.showSummary()
}

// Size each replacement screen before its first render.
func (m *rootModel) adopt(s tea.Model) (tea.Model, tea.Cmd) {
	m.screen = s
	m.reviewing = -1 // every stage change drops back to the live screen
	m.pushSize()
	return m, s.Init()
}

func (m *rootModel) handleRailKey(k tea.KeyMsg) (bool, tea.Model, tea.Cmd) {
	if m.reviewing >= 0 {
		switch k.String() {
		case "ctrl+c":
			return true, m, tea.Quit
		case "left":
			if m.reviewing > 0 {
				m.reviewing--
			}
			return true, m, nil
		case "right":
			m.reviewing++
			if m.reviewing >= int(m.stage) {
				m.reviewing = -1
			}
			return true, m, nil
		case "c", "C":
			switch wizardStage(m.reviewing) {
			case stageConnect:
				m.returnStage = m.stage
				m.returnScreen = m.screen
				m.reconfiguringConnect = true
				model, cmd := m.openConnectChooser()
				return true, model, cmd
			case stageMail:
				m.returnStage = m.stage
				m.returnScreen = m.screen
				m.reconfiguringMail = true
				m.stage = stageMail
				model, cmd := m.adopt(newSMTPModel(currentSMTPInputs()))
				return true, model, cmd
			}
			return true, m, nil
		case "esc", "enter":
			m.reviewing = -1
			return true, m, nil
		default:
			return true, m, nil
		}
	}
	if k.String() == "left" && m.canEnterReview() {
		m.reviewing = int(m.stage) - 1
		return true, m, nil
	}
	return false, m, nil
}

func (m *rootModel) canEnterReview() bool {
	if m.mode != consoleModeSetup || m.adminExistsAtStart() || m.stage == 0 || m.reconfiguringConnect || m.reconfiguringMail {
		return false
	}
	n, ok := m.screen.(arrowNavigable)
	return ok && n.arrowNavOK()
}

func (m *rootModel) displayStage() int {
	if m.reviewing >= 0 {
		return m.reviewing
	}
	return int(m.stage)
}

func reviewStageEditable(stage wizardStage) bool {
	return stage == stageConnect || stage == stageMail
}

func (m *rootModel) reviewBody(stage int) string {
	var b strings.Builder
	switch wizardStage(stage) {
	case stagePreflight:
		b.WriteString(tuiOK.Render("✓ Preflight") + "\n")
		b.WriteString(tuiHint.Render("Control plane verified before configuration."))
	case stageOwner:
		b.WriteString(tuiOK.Render("✓ Panel login") + "\n")
		b.WriteString(tuiHint.Render("Open the one-time setup link in the summary to verify your email or create your passkey."))
	case stageConnect:
		b.WriteString(tuiOK.Render("✓ Connection") + "\n")
		b.WriteString(tuiLabel.Render("method    ") + connectMethodLabel(m.result.connectMethod) + "\n")
		if m.result.panelURL != "" {
			b.WriteString(tuiLabel.Render("panel     ") + m.result.panelURL)
		}
	case stageMail:
		b.WriteString(tuiOK.Render("✓ Mail") + "\n")
		if m.mailDetail != "" {
			b.WriteString(tuiLabel.Render("relay     ") + m.mailDetail)
		} else {
			b.WriteString(tuiHint.Render("Skipped. Press c to configure now, or set up mail later in the panel."))
		}
	}
	if reviewStageEditable(wizardStage(stage)) {
		b.WriteString("\n\n" + tuiLabel.Render("c") + tuiHint.Render(" change · ") +
			tuiLabel.Render("←/→") + tuiHint.Render(" walk steps · ") +
			tuiLabel.Render("esc") + tuiHint.Render(" back"))
	} else {
		b.WriteString("\n\n" + tuiHint.Render("read-only · ") + tuiLabel.Render("←/→") +
			tuiHint.Render(" walk steps · ") + tuiLabel.Render("esc") + tuiHint.Render(" back"))
	}
	return b.String()
}

// pushSize gives the active screen the area left after the step rail.
func (m *rootModel) pushSize() {
	if m.height == 0 {
		return
	}
	if s, ok := m.screen.(sizeable); ok {
		// Reserve one extra row for huh's rendering beyond its height budget.
		avail := m.height - m.chromeHeight() - 1
		if avail < 1 {
			avail = 1
		}
		s.setSize(m.width, avail)
	}
}

// chromeHeight is the number of rows the root paints around the screen — the
// rail plus its blank separator, or 0 when the rail is hidden.
func (m *rootModel) chromeHeight() int {
	if m.mode != consoleModeSetup || m.adminExistsAtStart() {
		return 0
	}
	return lipgloss.Height(m.railWithHint()) + 1
}

func (m *rootModel) View() string {
	if m.screen == nil {
		return ""
	}
	if m.mode == consoleModeSetup && !m.adminExistsAtStart() {
		body := m.screen.View()
		if m.reviewing >= 0 {
			body = m.reviewBody(m.reviewing)
		}
		return m.railWithHint() + "\n\n" + body
	}
	return m.screen.View()
}

// adminExistsAtStart reports whether this run began with an Owner already
// present (a re-run). The rail only makes sense for the first-run linear wizard.
func (m *rootModel) adminExistsAtStart() bool {
	// First-run creation flips adminExists, but must keep its rail. Resuming an
	// unfinished browser login is still a re-run even though it renews a token.
	return m.result.alreadySetUp || (m.adminExists && !m.result.provisioned)
}

func (m *rootModel) rail() string {
	// Bootstrap is rail cell 0 and is always done by the time the wizard runs (an
	// open DB is the proof), so the wizard's own stages render starting at cell 1.
	return tuiStepRail(setupRailSteps, m.displayStage()+1)
}

// railWithHint appends a discoverability hint when ←/→ can walk the rail — while
// reviewing, or on a live screen that yields the arrows.
func (m *rootModel) railWithHint() string {
	r := m.rail()
	switch {
	case m.reviewing >= 0:
		// Mid-review both directions move; → eventually returns to the live step.
		r += tuiRailSep.Render("    ") + tuiRailTodo.Render("←/→ review steps")
	case m.canEnterReview():
		// At the live frontier only ← does anything — there's nothing ahead, so
		// don't advertise → and have it silently no-op.
		r += tuiRailSep.Render("    ") + tuiRailTodo.Render("← review steps")
	}
	return r
}

func (m *rootModel) openConnectChooser() (tea.Model, tea.Cmd) {
	initial := connectLocal
	if m.reconfiguringConnect {
		initial = m.result.connectMethod
		if initial == connectLocal && m.accessAud != "" {
			initial = connectCloudflare
		}
	}
	c := newConnectChooserModel(m.rootDomain, m.adminHost, m.panelHost, initial)
	c.detour = m.reconfiguringConnect
	if m.localAccess != nil {
		c.applyLocal = m.localAccess(m.ctx)
	}
	m.stage = stageConnect
	return m.adopt(c)
}

// applyConnectResult records the chosen connection outcome onto the result.
func (m *rootModel) applyConnectResult(msg connectResultMsg) {
	m.result.connectMethod = msg.method
	if msg.panelHostname != "" {
		m.result.panelHostname = msg.panelHostname
	}
	if msg.adminHostname != "" {
		m.result.adminHostname = msg.adminHostname
	}
	switch msg.method {
	case connectCloudflare:
		m.result.connectConfigured = true
		m.result.edgeConfigured = true
		if msg.edge != nil {
			m.accessAud = msg.edge.AccessAud
			m.result.edgeAud = msg.edge.AccessAud
			m.result.edgeRoutedHosts = msg.edge.RoutedHostnames
			m.result.edgeConfigPath = msg.edge.ConfigPath
		}
	case connectReverseProxy:
		m.accessAud = ""
		m.result.connectConfigured = true
		m.result.reverseProxyGuide = msg.guide
	default:
		m.accessAud = ""
	}
	m.result.panelURL = panelURLFor(msg.method, m.rootDomain, m.result.adminHostname)
}

func (m *rootModel) showSummary() (tea.Model, tea.Cmd) {
	m.stage = stageSummary
	routed := m.result.edgeRoutedHosts
	if len(routed) == 0 && m.result.connectMethod == connectReverseProxy && m.result.panelHostname != "" {
		routed = []string{m.result.panelHostname}
	}
	return m.adopt(&summaryModel{
		panelURL:      m.result.panelURL,
		ownerUsername: m.result.username,
		setupTokenURL: m.result.setupTokenURL,
		auditWarning:  m.result.auditWarning,
		accessLabel:   connectMethodLabel(m.result.connectMethod),
		storageLabel:  m.result.storageDetail,
		routedHosts:   routed,
		localHint:     m.result.connectMethod == connectLocal,
		alreadySetUp:  m.result.alreadySetUp,
		alerts:        m.readAlertRoute(),
	})
}

func (m *rootModel) startOwnerSetup() (tea.Model, tea.Cmd) {
	m.stage = stageOwner
	method := m.result.connectMethod
	adminHost := defaultAdminHostname(m.rootDomain, m.adminHost)
	if m.result.adminHostname != "" {
		adminHost = m.result.adminHostname
	}
	if m.adminExists && !m.result.provisioned {
		m.result.alreadySetUp = true
		if m.accessAud != "" {
			method = connectCloudflare
		}
	}
	base := "https://" + adminHost
	if method == connectLocal {
		base = localPanelURL(m.rootDomain, adminHost)
	}
	model := newSetupOwnerModel(m.ctx, m.store, base, m.osUser)
	model.probe = func() error { return checkPanelAccess(m.rootDomain, adminHost).err }
	return m.adopt(model)
}

// showStatus is the re-run landing: prove the backend is up, then point the
// operator at the panel without forcing any reconfiguration.
func (m *rootModel) showStatus() (tea.Model, tea.Cmd) {
	m.stage = stageSummary
	m.result.alreadySetUp = true
	method := connectLocal
	accessLabel := "configured (manage in panel)"
	if m.accessAud != "" {
		method = connectCloudflare
		accessLabel = connectMethodLabel(connectCloudflare)
	}
	m.result.panelURL = panelURLFor(method, m.rootDomain, m.result.adminHostname)
	return m.adopt(&summaryModel{
		panelURL:      m.result.panelURL,
		ownerUsername: m.result.username,
		setupTokenURL: m.result.setupTokenURL,
		auditWarning:  m.result.auditWarning,
		accessLabel:   accessLabel,
		storageLabel:  m.result.storageDetail,
		alreadySetUp:  true,
		localHint:     m.accessAud == "" && rootDomainEmbeddedIP(m.rootDomain) != "",
		alerts:        m.readAlertRoute(),
	})
}

func (m *rootModel) takeReturn() (wizardStage, tea.Model, bool) {
	if m.returnScreen == nil {
		return 0, nil, false
	}
	stage, screen := m.returnStage, m.returnScreen
	m.returnStage, m.returnScreen = 0, nil
	return stage, screen, true
}

func (m *rootModel) backFromDetour() (tea.Model, tea.Cmd) {
	if stage, screen, ok := m.takeReturn(); ok {
		if stage == stageSummary {
			if m.result.alreadySetUp {
				return m.showStatus()
			}
			return m.showSummary()
		}
		if stage == stageOwner {
			if owner, ok := screen.(*setupOwnerModel); ok && owner.err == nil {
				return m.startOwnerSetup()
			}
		}
		m.stage = stage
		m.screen = screen
		m.reviewing = -1
		m.pushSize()
		return m, nil
	}
	if m.result.alreadySetUp {
		return m.showStatus()
	}
	return m.showSummary()
}

// readAlertRoute reads the alert route afresh, so the summary shows a relay the
// Owner just configured with e.
func (m *rootModel) readAlertRoute() *alertRoute {
	if m.alertRoute == nil {
		return nil
	}
	r := m.alertRoute(m.ctx)
	return &r
}

func panelURLFor(method connectMethod, rootDomain, adminHostname string) string {
	if method != connectLocal {
		return "https://" + defaultAdminHostname(rootDomain, adminHostname)
	}
	return localPanelURL(rootDomain, adminHostname)
}
