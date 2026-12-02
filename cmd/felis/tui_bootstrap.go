package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	felis "felis.lolicon.best"

	tea "github.com/charmbracelet/bubbletea"
)

type hostBootstrapState int

const (
	hostBootstrapIntro hostBootstrapState = iota
	hostBootstrapWorkerInput
	hostBootstrapRunning
	hostBootstrapDone
	hostBootstrapError
)

type bootstrapModeOption struct {
	id    string
	label string
	desc  string
}

var bootstrapModeOptions = []bootstrapModeOption{
	{
		id:    "full",
		label: "Full control plane (主控全量模式)",
		desc:  "k3s, PostgreSQL, Web panel, Registry, Velocity, and game servers.",
	},
	{
		id:    "nano",
		label: "Felis-nano (仅登录控制)",
		desc:  "Lightweight account & auth control service without k3s or game hosting.",
	},
	{
		id:    "worker",
		label: "Worker node (子节点模式)",
		desc:  "k3s-agent and peer firewall only; joins an existing controller via join code.",
	},
}

type hostBootstrapDoneMsg struct {
	err error
}

type hostBootstrapModel struct {
	ctx            context.Context
	state          hostBootstrapState
	selected       int
	workerJoinCode string
	inputErr       string
	tempCodeFile   string
	completed      bool
	err            error
}

func newHostBootstrapModel(ctx context.Context) *hostBootstrapModel {
	return &hostBootstrapModel{ctx: ctx}
}

func (m *hostBootstrapModel) selectedMode() string {
	if m.selected >= 0 && m.selected < len(bootstrapModeOptions) {
		return bootstrapModeOptions[m.selected].id
	}
	return "full"
}

func (m *hostBootstrapModel) cleanupTempCodeFile() {
	if m.tempCodeFile != "" {
		_ = os.Remove(m.tempCodeFile)
		m.tempCodeFile = ""
	}
}

func (m *hostBootstrapModel) Init() tea.Cmd { return nil }

func (m *hostBootstrapModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case hostBootstrapDoneMsg:
		m.cleanupTempCodeFile()
		if msg.err != nil {
			m.state = hostBootstrapError
			m.err = msg.err
			return m, nil
		}
		m.state = hostBootstrapDone
		m.completed = true
		m.err = nil
		return m, nil

	case tea.KeyMsg:
		switch m.state {
		case hostBootstrapIntro:
			switch msg.String() {
			case "ctrl+c", "esc":
				return m, tea.Quit
			case "up", "k":
				if m.selected > 0 {
					m.selected--
				}
			case "down", "j":
				if m.selected < len(bootstrapModeOptions)-1 {
					m.selected++
				}
			case "1":
				m.selected = 0
			case "2":
				m.selected = 1
			case "3":
				m.selected = 2
			case "enter":
				if m.selectedMode() == "worker" {
					m.state = hostBootstrapWorkerInput
					m.inputErr = ""
					return m, nil
				}
				m.state = hostBootstrapRunning
				m.err = nil
				return m, m.runBootstrap()
			}
		case hostBootstrapWorkerInput:
			switch msg.Type {
			case tea.KeyCtrlC:
				return m, tea.Quit
			case tea.KeyEsc:
				m.state = hostBootstrapIntro
				m.inputErr = ""
				return m, nil
			case tea.KeyBackspace:
				if len(m.workerJoinCode) > 0 {
					m.workerJoinCode = m.workerJoinCode[:len(m.workerJoinCode)-1]
					m.inputErr = ""
				}
				return m, nil
			case tea.KeyEnter:
				code := strings.TrimSpace(m.workerJoinCode)
				if _, err := parseWorkerJoinCode(code); err != nil {
					m.inputErr = err.Error()
					return m, nil
				}
				m.workerJoinCode = code
				m.inputErr = ""
				m.state = hostBootstrapRunning
				m.err = nil
				return m, m.runBootstrap()
			case tea.KeyRunes:
				m.workerJoinCode += string(msg.Runes)
				m.inputErr = ""
				return m, nil
			}
		case hostBootstrapDone:
			switch msg.String() {
			case "ctrl+c", "esc", "enter":
				return m, tea.Quit
			}
		case hostBootstrapError:
			switch msg.String() {
			case "ctrl+c", "esc":
				return m, tea.Quit
			case "enter":
				m.state = hostBootstrapRunning
				m.err = nil
				return m, m.runBootstrap()
			}
		}
	}
	return m, nil
}

func (m *hostBootstrapModel) View() string {
	var b strings.Builder
	railAt := 0
	if m.state == hostBootstrapDone {
		railAt = 1
	}
	b.WriteString(tuiStepRail(setupRailSteps, railAt) + "\n\n")

	switch m.state {
	case hostBootstrapIntro:
		b.WriteString(tuiHint.Render("Select an installation mode for this host:") + "\n\n")
		for i, opt := range bootstrapModeOptions {
			cursor := "  "
			title := opt.label
			if i == m.selected {
				cursor = "▸ "
				title = tuiInfo(fmt.Sprintf("%d. %s", i+1, opt.label))
			} else {
				title = fmt.Sprintf("%d. %s", i+1, opt.label)
			}
			b.WriteString(cursor + title + "\n")
			b.WriteString("    " + tuiHint.Render(opt.desc) + "\n")
		}
		b.WriteString("\n" + tuiWarn.Render("Run this on a Linux host or VM. It changes system services.") + "\n")
		b.WriteString("\n" + tuiSeparator() + "\n")
		b.WriteString(tuiAction("↑/↓", "select mode", "enter", "continue", "esc", "cancel"))
	case hostBootstrapWorkerInput:
		b.WriteString(tuiInfo("Worker node (子节点模式)") + "\n\n")
		b.WriteString(tuiHint.Render("On the controller, run: sudo felis node join-code --name <node-name>") + "\n")
		b.WriteString(tuiHint.Render("Paste the felis-worker-v1:... join code below and press Enter:") + "\n\n")
		masked := "(waiting for paste...)"
		if n := len(strings.TrimSpace(m.workerJoinCode)); n > 0 {
			masked = fmt.Sprintf("[%d chars entered, hidden]", n)
		}
		b.WriteString("  Join code: " + masked + "\n")
		if m.inputErr != "" {
			b.WriteString("\n" + tuiWarn.Render("Invalid join code: "+m.inputErr) + "\n")
		}
		b.WriteString("\n" + tuiSeparator() + "\n")
		b.WriteString(tuiAction("enter", "join cluster", "esc", "back"))
	case hostBootstrapRunning:
		b.WriteString(tuiHint.Render("Running host bootstrap ("+m.selectedMode()+")...") + "\n")
		b.WriteString(tuiInfo("The terminal is handed to the installer until it finishes.") + "\n")
	case hostBootstrapDone:
		b.WriteString(tuiSuccessBanner("Host bootstrap completed ("+m.selectedMode()+").") + "\n\n")
		switch m.selectedMode() {
		case "worker":
			b.WriteString(tuiInfo("Worker node joined under quarantine. Approve it from the controller or the Web panel.") + "\n")
		case "nano":
			b.WriteString(tuiInfo("Felis-nano installed. Run 'sudo felis nano setup' to finish account setup.") + "\n")
		default:
			b.WriteString(tuiInfo("Continue to choose how the panel is reached, set up mail and create the Owner account.") + "\n")
		}
		b.WriteString("\n" + tuiSeparator() + "\n")
		b.WriteString(tuiAction("enter", "continue", "esc", "continue"))
	case hostBootstrapError:
		b.WriteString(tuiErrorBanner("Host bootstrap failed.") + "\n\n")
		if m.err != nil {
			b.WriteString(tuiHint.Render(m.err.Error()) + "\n")
		}
		// The installer streams on the normal screen during the run; alt-screen
		// restores it on exit, so the full log is still there to inspect.
		b.WriteString(tuiHint.Render("The installer's full output remains on screen after you exit.") + "\n")
		b.WriteString("\n" + tuiSeparator() + "\n")
		b.WriteString(tuiAction("enter", "retry", "esc", "exit"))
	}
	return b.String()
}

func (m *hostBootstrapModel) runBootstrap() tea.Cmd {
	exe, err := os.Executable()
	if err != nil {
		return func() tea.Msg { return hostBootstrapDoneMsg{err: err} }
	}
	env := append(os.Environ(),
		"FELIS_BOOTSTRAP_FROM_TUI=1",
		"FELIS_BOOTSTRAP_BINARY="+exe,
		"FELIS_INSTALL_MODE="+m.selectedMode(),
	)
	if m.selectedMode() == "worker" {
		f, err := os.CreateTemp("", "felis-worker-code-*")
		if err != nil {
			return func() tea.Msg { return hostBootstrapDoneMsg{err: err} }
		}
		if err := f.Chmod(0o600); err != nil {
			f.Close()
			_ = os.Remove(f.Name())
			return func() tea.Msg { return hostBootstrapDoneMsg{err: err} }
		}
		if _, err := f.WriteString(strings.TrimSpace(m.workerJoinCode) + "\n"); err != nil {
			f.Close()
			_ = os.Remove(f.Name())
			return func() tea.Msg { return hostBootstrapDoneMsg{err: err} }
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(f.Name())
			return func() tea.Msg { return hostBootstrapDoneMsg{err: err} }
		}
		m.tempCodeFile = f.Name()
		env = append(env, "FELIS_WORKER_JOIN_CODE_FILE="+f.Name())
	}
	cmd := exec.CommandContext(m.ctx, "bash", "-s")
	cmd.Stdin = strings.NewReader(felis.BootstrapScript())
	cmd.Env = env
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return hostBootstrapDoneMsg{err: err}
	})
}

func runHostBootstrapTUI(ctx context.Context) (string, bool, error) {
	// Leave alt-screen while the installer streams output, then restore the wizard display.
	final, err := tea.NewProgram(newHostBootstrapModel(ctx), tea.WithAltScreen()).Run()
	if err != nil {
		return "", false, err
	}
	m, ok := final.(*hostBootstrapModel)
	if !ok {
		return "", false, errors.New("unexpected bootstrap model type")
	}
	m.cleanupTempCodeFile()
	return m.selectedMode(), m.completed, m.err
}
