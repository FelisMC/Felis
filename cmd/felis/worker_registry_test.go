package main

import (
	"strings"
	"testing"
)

func TestPlanRegistryMirror(t *testing.T) {
	// Same file deploy/install.sh writes on the controller.
	want := "mirrors:\n  \"registry.felis.svc:5000\":\n    endpoint:\n      - \"http://10.43.7.9:5000\"\n"
	got, err := planRegistryMirror(nil, false, "felis", "10.43.7.9")
	if err != nil || got != want {
		t.Fatalf("no file: got %q, %v; want %q", got, err, want)
	}

	got, err = planRegistryMirror([]byte(want), true, "felis", "10.43.7.9")
	if err != nil || got != "" {
		t.Fatalf("mirror already there: got %q, %v; want no write", got, err)
	}

	other := []byte("mirrors:\n  docker.io:\n    endpoint:\n      - \"https://mirror.example\"\n")
	got, err = planRegistryMirror(other, true, "felis", "10.43.7.9")
	if err == nil || got != "" || !strings.Contains(err.Error(), "registry.felis.svc:5000 -> http://10.43.7.9:5000") {
		t.Fatalf("other mirrors: got %q, %v; want no write and instructions", got, err)
	}
}
