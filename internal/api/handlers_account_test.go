package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOpLoginApprovalNeedsAnIdentityConfirmedInGame(t *testing.T) {
	const staffUUID = "6f1c3d1e-5b7a-4c2e-9d4f-0a1b2c3d4e5f"
	ctx := context.Background()
	f := newFakeRepo()
	f.seedUser(UserView{ID: "u-mod", Username: "mod", Role: "admin"})
	f.seedUser(UserView{ID: "u-op", Username: "opuser", Email: "op@example.test", Role: "admin"})
	if err := f.CreateOpLoginRequest(ctx, NewOpLoginRequest{ID: "req-1", UserID: "u-op", Email: "op@example.test",
		ExpiresAt: time.Unix(1_700_000_600, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := f.LinkAccount(ctx, "u-mod", staffUUID, authSourceMojang); err != nil {
		t.Fatal(err)
	}
	h := newTestAPI(f, newFakeCluster()).InternalHandler()
	approve := func() *httptest.ResponseRecorder {
		return do(h, "POST", "/api/v1/internal/op-login/req-1/approve",
			`{"approver_uuid":"`+staffUUID+`","username":"opuser"}`, jsonHeader)
	}

	if w := do(h, "GET", "/api/v1/internal/op-login/req-1?approver_uuid="+staffUUID, "", nil); w.Code != http.StatusForbidden || decodeErr(t, w) != "link_unconfirmed" {
		t.Fatalf("show by a lookup-linked identity = %d %s, want 403 link_unconfirmed", w.Code, w.Body)
	}
	if w := approve(); w.Code != http.StatusForbidden || decodeErr(t, w) != "link_unconfirmed" {
		t.Fatalf("approve by a lookup-linked identity = %d %s, want 403 link_unconfirmed", w.Code, w.Body)
	}
	if got := f.opLogins["req-1"].status; got != "pending" {
		t.Fatalf("request status after refusal = %q, want pending", got)
	}

	if err := f.CreateLinkCode(ctx, "CONFIRM1", staffUUID, authSourceMojang, time.Unix(1_700_000_600, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.VerifyLinkCode(ctx, "u-mod", "CONFIRM1", time.Unix(1_700_000_000, 0)); err != nil {
		t.Fatal(err)
	}
	if w := approve(); w.Code != http.StatusOK {
		t.Fatalf("approve after the in-game code = %d %s, want 200", w.Code, w.Body)
	}
}

// acctBody decodes a success body into a generic object for field assertions.
func acctBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body not JSON: %v (%s)", err, w.Body.String())
	}
	return m
}
