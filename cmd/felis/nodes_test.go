package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestNativeWorkerJoinConfig(t *testing.T) {
	gotURL, err := normalizeControllerURL("203.0.113.10")
	if err != nil || gotURL != "https://203.0.113.10:6443" {
		t.Fatalf("normalizeControllerURL(IP) = %q, %v; want https://203.0.113.10:6443", gotURL, err)
	}
	dir := t.TempDir()
	tokPath := dir + "/token"
	if err := writeWorkerAgentConfig(dir+"/config.yaml.d", tokPath, "worker-1", gotURL, "K10test::tok"); err != nil {
		t.Fatalf("writeWorkerAgentConfig: %v", err)
	}
}

func TestValidateNodeTokenTTL(t *testing.T) {
	for _, bad := range []time.Duration{-time.Minute, 0, time.Hour + time.Second, 24 * time.Hour} {
		if err := validateNodeTokenTTL(bad); err == nil {
			t.Errorf("validateNodeTokenTTL(%s) accepted, want error", bad)
		}
	}
	for _, good := range []time.Duration{time.Second, 10 * time.Minute, time.Hour} {
		if err := validateNodeTokenTTL(good); err != nil {
			t.Errorf("validateNodeTokenTTL(%s) = %v, want nil", good, err)
		}
	}
}

func TestReadJoinToken(t *testing.T) {
	if _, err := readJoinToken("K10argv", "", nil, nil, false); err == nil {
		t.Fatal("expected argv --token to be rejected")
	}

	dir := t.TempDir()
	tf := filepath.Join(dir, "tok")
	if err := os.WriteFile(tf, []byte("  K10filetoken  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readJoinToken("", tf, nil, nil, false)
	if err != nil || got != "K10filetoken" {
		t.Fatalf("readJoinToken(file) = %q, %v; want K10filetoken", got, err)
	}

	got, err = readJoinToken("", "-", strings.NewReader("K10stdin-dash\n"), nil, false)
	if err != nil || got != "K10stdin-dash" {
		t.Fatalf("readJoinToken(-) = %q, %v; want K10stdin-dash", got, err)
	}

	var stderr bytes.Buffer
	got, err = readJoinToken("", "", strings.NewReader("K10prompted\n"), &stderr, true)
	if err != nil || got != "K10prompted" || !strings.Contains(stderr.String(), "Controller join token:") {
		t.Fatalf("readJoinToken(interactive) = %q, %v, prompt=%q", got, err, stderr.String())
	}

	if _, err := readJoinToken("", "", strings.NewReader("  \n"), nil, false); err == nil {
		t.Fatal("expected empty token to be rejected")
	}
}

func TestRunNodeBootstrapRefusesHelmInstaller(t *testing.T) {
	var stderr bytes.Buffer
	rc := runNodeBootstrap(context.Background(), "worker", nil, io.Discard, &stderr)
	if rc != 1 {
		t.Fatalf("runNodeBootstrap rc = %d, want 1", rc)
	}
	if !strings.Contains(stderr.String(), "Helm-based") {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}
