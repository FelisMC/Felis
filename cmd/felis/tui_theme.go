package main

import (
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
)

func felisTheme() *huh.Styles {
	t := huh.ThemeBase(true)

	f := &t.Focused
	f.Base = f.Base.BorderForeground(cPrimary)
	f.Card = f.Base
	f.Title = lipgloss.NewStyle().Foreground(cPrimary).Bold(true)
	f.NoteTitle = f.Title
	f.Description = lipgloss.NewStyle().Foreground(cDim)
	f.ErrorIndicator = lipgloss.NewStyle().Foreground(cError).SetString(" ✗")
	f.ErrorMessage = lipgloss.NewStyle().Foreground(cError)

	f.SelectSelector = lipgloss.NewStyle().Foreground(cPrimary).SetString("▸ ")
	f.Option = lipgloss.NewStyle().Foreground(cDim)
	f.UnselectedOption = lipgloss.NewStyle().Foreground(cDim)
	f.SelectedOption = lipgloss.NewStyle().Foreground(cPrimary).Bold(true)
	f.NextIndicator = lipgloss.NewStyle().Foreground(cAccent).MarginLeft(1).SetString("→")
	f.PrevIndicator = lipgloss.NewStyle().Foreground(cAccent).MarginRight(1).SetString("←")

	f.TextInput.Cursor = lipgloss.NewStyle().Foreground(cPrimary)
	f.TextInput.Prompt = lipgloss.NewStyle().Foreground(cPrimary)
	f.TextInput.Placeholder = lipgloss.NewStyle().Foreground(cDim)
	f.TextInput.Text = lipgloss.NewStyle().Foreground(cWhite)

	button := lipgloss.NewStyle().Padding(0, 2).MarginRight(1)
	f.FocusedButton = button.Foreground(cWhite).Background(cPrimary).Bold(true)
	f.BlurredButton = button.Foreground(cWhite).Background(cBgDark)

	// Blurred mirrors focused without the left bar and with a dim title, so the active field stands out.
	t.Blurred = *f
	t.Blurred.Base = f.Base.BorderStyle(lipgloss.HiddenBorder())
	t.Blurred.Card = t.Blurred.Base
	t.Blurred.Title = lipgloss.NewStyle().Foreground(cDim).Bold(true)
	t.Blurred.NextIndicator = lipgloss.NewStyle()
	t.Blurred.PrevIndicator = lipgloss.NewStyle()

	// Help line at the bottom of every form.
	t.Help.ShortKey = lipgloss.NewStyle().Foreground(cPrimary)
	t.Help.ShortDesc = lipgloss.NewStyle().Foreground(cDim)
	t.Help.ShortSeparator = lipgloss.NewStyle().Foreground(cDim)
	t.Help.FullKey = t.Help.ShortKey
	t.Help.FullDesc = t.Help.ShortDesc
	t.Help.FullSeparator = t.Help.ShortSeparator

	return t
}

var felisFormStyles = felisTheme()

// newFelisForm applies the Felis theme, the same on light and dark terminals, with help and inline errors shown.
func newFelisForm(groups ...*huh.Group) *huh.Form {
	return huh.NewForm(groups...).
		WithTheme(huh.ThemeFunc(func(bool) *huh.Styles { return felisFormStyles })).
		WithShowHelp(true).
		WithShowErrors(true)
}
