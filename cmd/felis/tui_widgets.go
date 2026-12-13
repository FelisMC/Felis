package main

import (
	"strings"
)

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
