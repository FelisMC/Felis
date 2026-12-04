package felis

import (
	"errors"
	"testing"
)

func TestLegacyBootstrapScriptRejectedForHelmInstaller(t *testing.T) {
	if SupportsLegacyBootstrap(BootstrapScript()) {
		t.Fatal("embedded Helm install.sh must not advertise FELIS_INSTALL_MODE")
	}
	if _, err := LegacyBootstrapScript(); !errors.Is(err, ErrLegacyBootstrapUnsupported) {
		t.Fatalf("LegacyBootstrapScript() err = %v, want %v", err, ErrLegacyBootstrapUnsupported)
	}
	if !SupportsLegacyBootstrap("#!/bin/sh\nFELIS_INSTALL_MODE=reconfigure\n") {
		t.Fatal("expected legacy script containing FELIS_INSTALL_MODE to be accepted")
	}
}
