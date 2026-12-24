package main

import (
	"context"
	"fmt"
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

	step    pickStep
	sp      spinner.Model
	cl      client.Client
	servers []haltableServer
	pick    string // huh-bound selected server name
	outcome O
	err     error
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
		m.step = pickChoosing
		return m, m.show(m.buildForm())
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
		if handled, cmd := m.handleKey(msg.String()); handled {
			return m, cmd
		}
	}
	if m.step != pickChoosing {
		return m, nil
	}
	state, cmd := m.drive(msg)
	switch state {
	case huh.StateCompleted:
		m.step = pickWorking
		return m, tea.Batch(m.sp.Tick, m.performCmd())
	case huh.StateAborted:
		return m, tea.Quit
	}
	return m, cmd
}

func (m *pickModel[O]) handleKey(key string) (bool, tea.Cmd) {
	switch m.step {
	case pickDone:
		if key == "ctrl+c" || key == "esc" || key == "enter" {
			return true, m.result
		}
		return true, nil
	case pickChoosing:
		if key == "ctrl+c" || key == "esc" {
			return true, tea.Quit
		}
		return false, nil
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
