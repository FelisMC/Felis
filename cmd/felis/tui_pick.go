package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type pickStep int

const (
	pickLoading pickStep = iota // building the cluster client and listing servers
	pickChoosing
	pickConfirming
	pickWorking
	pickDone // outcome card, or the empty or failed note
)

// pickAction describes one operation on a server chosen from a list.
type pickAction[O any] struct {
	title, description, note string
	working                  string // shown before the server's name
	failed, empty            string

	list    func(context.Context, client.Client) ([]haltableServer, error)
	label   func(haltableServer) string
	confirm func(haltableServer) *huh.Confirm // asked before perform; nil asks nothing
	perform func(ctx context.Context, cl client.Client, name string) (O, error)
	report  func(O) (headline, card string)
}

type pickListMsg struct {
	cl      client.Client
	servers []haltableServer
	err     error
}

type pickPerformedMsg[O any] struct {
	outcome O
	err     error
}

// pickResultMsg ends the console; done is false when there was no server to pick.
type pickResultMsg[O any] struct {
	outcome O
	done    bool
	err     error
}

type pickModel[O any] struct {
	sizedForm
	ctx    context.Context
	action pickAction[O]

	step      pickStep
	sp        spinner.Model
	cl        client.Client
	servers   []haltableServer
	pick      string // huh-bound selected server name
	confirmed bool   // huh-bound answer to action.confirm
	outcome   O
	err       error
}

func newPickModel[O any](ctx context.Context, action pickAction[O]) *pickModel[O] {
	return &pickModel[O]{ctx: ctx, action: action, sp: newTUISpinner()}
}

func (m *pickModel[O]) Init() tea.Cmd { return tea.Batch(m.sp.Tick, m.load) }

func (m *pickModel[O]) load() tea.Msg {
	cl, err := buildSystemServerClient()
	if err != nil {
		return pickListMsg{err: fmt.Errorf("connect to cluster: %w", err)}
	}
	servers, err := m.action.list(m.ctx, cl)
	if err != nil {
		return pickListMsg{err: fmt.Errorf("list servers: %w", err)}
	}
	return pickListMsg{cl: cl, servers: servers}
}

func (m *pickModel[O]) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case pickListMsg:
		m.cl, m.servers, m.err = msg.cl, msg.servers, msg.err
		if len(m.servers) == 0 {
			m.step = pickDone
			return m, nil
		}
		return m, m.choose()
	case pickPerformedMsg[O]:
		m.step, m.outcome, m.err = pickDone, msg.outcome, msg.err
		return m, nil
	case spinner.TickMsg:
		if m.step != pickLoading && m.step != pickWorking {
			return m, nil
		}
		var cmd tea.Cmd
		m.sp, cmd = m.sp.Update(msg)
		return m, cmd
	case tea.KeyPressMsg:
		if handled, cmd := m.handleKey(msg); handled {
			return m, cmd
		}
	}
	if m.step != pickChoosing && m.step != pickConfirming {
		return m, nil
	}
	state, cmd := m.drive(msg)
	switch state {
	case huh.StateCompleted:
		return m, m.submitted()
	case huh.StateAborted:
		return m, tea.Quit
	}
	return m, cmd
}

func (m *pickModel[O]) choose() tea.Cmd {
	m.step = pickChoosing
	return m.show(m.buildForm())
}

func (m *pickModel[O]) submitted() tea.Cmd {
	if m.step == pickChoosing && m.action.confirm != nil {
		m.step, m.confirmed = pickConfirming, false
		return m.show(newFelisForm(huh.NewGroup(m.action.confirm(m.picked()).Value(&m.confirmed))))
	}
	if m.step == pickConfirming && !m.confirmed {
		return m.choose()
	}
	m.step = pickWorking
	return tea.Batch(m.sp.Tick, m.performCmd())
}

func (m *pickModel[O]) picked() haltableServer {
	return m.servers[slices.IndexFunc(m.servers, func(s haltableServer) bool { return s.name == m.pick })]
}

func (m *pickModel[O]) handleKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	key := msg.String()
	switch m.step {
	case pickDone:
		if key == "ctrl+c" || key == "esc" || key == "enter" {
			return true, m.result
		}
		return true, nil
	case pickChoosing:
		if m.leaves(msg) {
			return true, tea.Quit
		}
		return false, nil
	case pickConfirming:
		if key == "esc" {
			return true, m.choose()
		}
		return false, nil
	case pickWorking:
		if key == "ctrl+c" {
			return true, func() tea.Msg { return pickResultMsg[O]{err: errConsoleInterrupted} }
		}
		return true, nil
	default:
		if key == "ctrl+c" {
			return true, tea.Quit
		}
		return true, nil
	}
}

func (m *pickModel[O]) performCmd() tea.Cmd {
	cl, name := m.cl, m.pick
	return func() tea.Msg {
		out, err := m.action.perform(m.ctx, cl, name)
		return pickPerformedMsg[O]{outcome: out, err: err}
	}
}

func (m *pickModel[O]) result() tea.Msg {
	return pickResultMsg[O]{outcome: m.outcome, done: m.err == nil && len(m.servers) > 0, err: m.err}
}

func (m *pickModel[O]) buildForm() *huh.Form {
	opts := make([]huh.Option[string], 0, len(m.servers))
	for _, s := range m.servers {
		opts = append(opts, huh.NewOption(m.action.label(s), s.name))
	}
	return newFelisForm(huh.NewGroup(
		huh.NewSelect[string]().
			Title(m.action.title).
			Description(m.action.description).
			Value(&m.pick).
			Options(opts...),
		huh.NewNote().Description(m.action.note),
	))
}

func (m *pickModel[O]) View() tea.View { return tea.NewView(m.content()) }

func (m *pickModel[O]) content() string {
	switch m.step {
	case pickLoading:
		return tuiBusy(m.sp, "Connecting to the cluster…")
	case pickWorking:
		return tuiBusy(m.sp, m.action.working+" "+m.pick+"…")
	case pickDone:
		return m.doneView()
	default:
		return m.form.View()
	}
}

func (m *pickModel[O]) doneView() string {
	var b strings.Builder
	switch {
	case m.err != nil:
		b.WriteString(tuiWarn.Render(m.action.failed) + "\n\n")
		b.WriteString(tuiCardStyle.Render(m.err.Error()) + "\n\n")
	case len(m.servers) == 0:
		b.WriteString(tuiHint.Render(m.action.empty) + "\n\n")
	default:
		headline, card := m.action.report(m.outcome)
		b.WriteString(tuiSuccessBanner(headline) + "\n\n")
		b.WriteString(tuiCardStyle.Render(card) + "\n\n")
	}
	b.WriteString(tuiAction("enter", "continue"))
	return b.String()
}
