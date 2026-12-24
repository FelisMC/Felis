package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"felis.lolicon.best/internal/authfactor"
	"felis.lolicon.best/internal/nodecontrol"
)

type countingNodeControl struct {
	NodeControl
	starts int
}

func (c *countingNodeControl) Start(context.Context, nodecontrol.Request, string) (nodecontrol.Task, error) {
	c.starts++
	return nodecontrol.Task{ID: "task"}, nil
}

func TestConsoleMoveRefusesAnOwnerItWouldLockOut(t *testing.T) {
	repo := newFakeRepo()
	repo.passkeyCreds["owner-key"] = PasskeyCredential{ID: "owner-key", UserID: "owner", Domain: "console.old.example", UserVerified: true}
	control := &countingNodeControl{}
	a := newTestAPI(repo, newFakeCluster())
	a.RootDomain = "old.example"
	a.Mailer = &acceptingRelay{}
	a.NodeControl = control
	a.LookupHost = func(context.Context, string) ([]string, error) { return []string{"192.0.2.10"}, nil }
	start := func(body string) string {
		t.Helper()
		w := do(a.ExternalHandler(), "POST", "https://op.console.old.example/api/v1/settings/node-control/tasks", body, jsonHeader)
		if w.Code == 202 {
			return "started"
		}
		return decodeErr(t, w)
	}
	const newDomain = `{"action":"domain-set","params":{"domain":"new.example"},"confirmMaintenance":true}`
	const newPanelHost = `{"action":"connection-configure","params":{"mode":"local","panelHost":"play.old.example"},"confirmMaintenance":true}`
	const samePanelHost = `{"action":"connection-configure","params":{"mode":"local","panelHost":"console.old.example"},"confirmMaintenance":true}`

	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	for _, body := range []string{newDomain, newPanelHost} {
		if got := start(body); got != "console_move_needs_sign_in" {
			t.Errorf("passkey only, %s: %s", body, got)
		}
	}
	if control.starts != 0 {
		t.Fatalf("refused changes reached the host: %d starts", control.starts)
	}

	if got := start(samePanelHost); got != "started" {
		t.Errorf("a change that keeps the passkeys: %s", got)
	}
	enc, err := authfactor.EncryptSecret(a.FactorSecretKey, "owner", authfactor.GenerateTOTPSecret())
	if err != nil {
		t.Fatal(err)
	}
	repo.totps = map[string]TOTPRecord{"owner": {UserID: "owner", SecretEnc: enc}}
	if got := start(newDomain); got != "started" {
		t.Errorf("an owner with TOTP: %s", got)
	}
	delete(repo.totps, "owner")
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", EmailVerified: true, ViaAdminAccess: true}}
	if got := start(newDomain); got != "started" {
		t.Errorf("an owner with a verified email: %s", got)
	}
}

func TestTOTPStaysWhileThePasskeyBelongsToAnotherDomain(t *testing.T) {
	repo := newFakeRepo()
	a := newTestAPI(repo, newFakeCluster())
	a.Passkey = &fakePasskeyVerifier{}
	a.External = staticExternal{p: &Principal{UserID: "owner", Role: "owner", ViaAdminAccess: true}}
	enc, err := authfactor.EncryptSecret(a.FactorSecretKey, "owner", authfactor.GenerateTOTPSecret())
	if err != nil {
		t.Fatal(err)
	}
	repo.totps = map[string]TOTPRecord{"owner": {UserID: "owner", SecretEnc: enc}}
	remove := func(passkeyDomain string) *httptest.ResponseRecorder {
		repo.passkeyCreds["key"] = PasskeyCredential{ID: "key", UserID: "owner", Domain: passkeyDomain, UserVerified: true}
		return do(a.ExternalHandler(), "DELETE", "https://op.console."+testRoot+"/api/v1/account/totp", "", jsonHeader)
	}

	if w := remove("console.old.example"); w.Code != http.StatusConflict || decodeErr(t, w) != "last_auth_factor" {
		t.Fatalf("with a passkey of another domain = %d (%s), want 409 last_auth_factor", w.Code, w.Body.String())
	}
	if _, kept := repo.totps["owner"]; !kept {
		t.Fatal("the refused removal deleted the authenticator")
	}
	if w := remove(testPasskeyDomain); w.Code != http.StatusOK {
		t.Fatalf("with a passkey of this domain = %d (%s)", w.Code, w.Body.String())
	}
}
