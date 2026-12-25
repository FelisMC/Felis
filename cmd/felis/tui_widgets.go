package main

import (
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// sizedForm keeps its form at the terminal's size; huh falls back to 80 columns on its own.
type sizedForm struct {
	form          *huh.Form
	width, height int
}

func (s *sizedForm) setSize(w, h int) {
	s.width, s.height = w, h
	if s.form != nil {
		s.form = s.form.WithWidth(w).WithHeight(h)
	}
}

// show replaces the form on screen.
func (s *sizedForm) show(f *huh.Form) tea.Cmd {
	if s.width > 0 {
		f = f.WithWidth(s.width).WithHeight(s.height)
	}
	s.form = f
	return f.Init()
}

// drive passes msg to the form and returns the state it is left in.
func (s *sizedForm) drive(msg tea.Msg) (huh.FormState, tea.Cmd) {
	next, cmd := s.form.Update(msg)
	if f, ok := next.(*huh.Form); ok {
		s.form = f
	}
	return s.form.State, cmd
}

// leaves reports whether msg closes the form's screen; esc first ends the filter of a list that has one.
func (s *sizedForm) leaves(msg tea.KeyPressMsg) bool {
	switch msg.String() {
	case "ctrl+c":
		return true
	case "esc":
		return !key.Matches(msg, s.form.KeyBinds()...)
	default:
		return false
	}
}

func newTUISpinner() spinner.Model {
	return spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(tuiLabel))
}

func tuiBusy(sp spinner.Model, text string) string {
	return "  " + sp.View() + " " + tuiHint.Render(text) + "\n"
}

func tuiAction(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, tuiLabel.Render(pairs[i])+" "+tuiHint.Render(pairs[i+1]))
	}
	return tuiActionBar.Render(strings.Join(parts, "  ·  "))
}

func tuiSuccessBanner(msg string) string {
	return tuiCardFocusedStyle.Render(tuiOK.Render("✓ " + msg))
}

// Wrap URLs without truncation; concatenating lines must reproduce the original token-bearing URL.
func wrapDisplayURL(u string, width int) []string {
	if width <= 0 {
		width = 70
	}
	var lines []string
	for len(u) > width {
		cut := width
		if i := strings.LastIndexByte(u[:width], '='); i >= 0 && i >= width/2 {
			cut = i + 1
		} else if i := strings.LastIndexByte(u[:width], '/'); i >= 0 && i >= width/2 {
			cut = i + 1
		}
		lines = append(lines, u[:cut])
		u = u[cut:]
	}
	if u != "" {
		lines = append(lines, u)
	}
	return lines
}
