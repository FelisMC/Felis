package main

import "testing"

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
