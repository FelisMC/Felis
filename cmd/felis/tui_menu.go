package main

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"
)

// The zero operation provisions an owner.
type bgOperation int

const (
	bgProvisionOwner bgOperation = iota
	bgAddOperator
	bgHaltServer
	bgSyncBackup
)

type menuChoiceMsg struct{ op bgOperation }

type menuModel struct {
	sizedForm
	choice bgOperation
}

func newMenuModel() *menuModel {
	m := &menuModel{}
	m.form = newFelisForm(huh.NewGroup(
		huh.NewSelect[bgOperation]().
			Title("Break-glass console").
			Description("Local root recovery. Choose an operation.").
			Value(&m.choice).
			Options(
				// Owner provisioning comes first, so the common recovery flow is a single Enter.
				huh.NewOption("Provision or reset the Owner account", bgProvisionOwner),
				huh.NewOption("Add an Operator account", bgAddOperator),
				huh.NewOption("Halt a running server", bgHaltServer),
				huh.NewOption("Back up a world now (Sync)", bgSyncBackup),
			),
		huh.NewNote().Description(
			"Owner reset re-enables local session sign-in. Adding an Operator mints an "+
				"additional staff admin and leaves the global auth toggle untouched."),
	))
	return m
}

func (m *menuModel) Init() tea.Cmd { return m.form.Init() }

func (m *menuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "ctrl+c", "esc":
			// Backing out of the top-level menu cancels the whole console with no account created.
			return m, tea.Quit
		}
	}

	state, cmd := m.drive(msg)
	switch state {
	case huh.StateCompleted:
		op := m.choice
		return m, func() tea.Msg { return menuChoiceMsg{op: op} }
	case huh.StateAborted:
		return m, tea.Quit
	}
	return m, cmd
}

func (m *menuModel) View() string { return m.form.View() }
