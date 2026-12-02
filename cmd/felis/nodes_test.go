package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestWorkerJoinCodeRoundTripAndValidation(t *testing.T) {
	want := workerJoinBundle{
		Name:       "worker-1",
		Server:     "https://203.0.113.10:6443",
		RegistryIP: "10.43.10.20",
		Peers:      "203.0.113.10/32",
		K3sVersion: "v1.36.4+k3s1",
		Token:      "K100123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef::abcdef.0123456789abcdef",
	}
	code, err := encodeWorkerJoinCode(want)
	if err != nil {
		t.Fatalf("encodeWorkerJoinCode: %v", err)
	}
	got, err := parseWorkerJoinCode(code)
	if err != nil {
		t.Fatalf("parseWorkerJoinCode: %v", err)
	}
	if got != want {
		t.Fatalf("round-trip mismatch:\n got: %+v\nwant: %+v", got, want)
	}

	bad := want
	bad.Name = "worker-1\nTOKEN=evil"
	if _, err := encodeWorkerJoinCode(bad); err == nil {
		t.Fatal("expected newline in field to be rejected")
	}
	if _, err := parseWorkerJoinCode("invalid-prefix:abc"); err == nil {
		t.Fatal("expected invalid prefix to be rejected")
	}
}


func TestHostBootstrapTUIModeSelectionAndWorkerInput(t *testing.T) {
	m := newHostBootstrapModel(t.Context())
	if v := m.View(); !strings.Contains(v, "Full control plane") || !strings.Contains(v, "Felis-nano") || !strings.Contains(v, "Worker node") {
		t.Fatalf("expected all three install modes in TUI view, got:\n%s", v)
	}
	// Press '3' then Enter to pick Worker mode -> transitions to worker join-code prompt.
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	m = next.(*hostBootstrapModel)
	if m.selectedMode() != "worker" {
		t.Fatalf("selectedMode = %q, want worker", m.selectedMode())
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(*hostBootstrapModel)
	if m.state != hostBootstrapWorkerInput {
		t.Fatalf("state = %v, want hostBootstrapWorkerInput", m.state)
	}
	// Pressing Enter with invalid code stays on input screen with error.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(*hostBootstrapModel)
	if m.state != hostBootstrapWorkerInput || m.inputErr == "" {
		t.Fatalf("expected validation error on empty join code, state=%v err=%q", m.state, m.inputErr)
	}
	// Esc goes back to mode selector.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(*hostBootstrapModel)
	if m.state != hostBootstrapIntro {
		t.Fatalf("state after Esc = %v, want hostBootstrapIntro", m.state)
	}
}
