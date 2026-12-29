package api

import (
	"net/http"
	"testing"
)

func TestOpsTokenChangesTheAccessMethodOnlyToDirectAccess(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"direct access", `{"action":"connection-configure","params":{"mode":"local"},"confirmMaintenance":true}`, http.StatusAccepted},
		{"another admin host", `{"action":"connection-configure","params":{"mode":"local","adminHost":"op.attacker.example"},"confirmMaintenance":true}`, http.StatusForbidden},
		{"a trusted proxy", `{"action":"connection-configure","params":{"mode":"reverse-proxy","adminHost":"op.play.example","trustedProxies":"192.0.2.1"},"confirmMaintenance":true}`, http.StatusForbidden},
		{"a tunnel", `{"action":"connection-configure","params":{"mode":"cloudflare","adminHost":"op.play.example"},"secrets":{"tunnelToken":"t"},"confirmMaintenance":true}`, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := &countingNodeControl{}
			a := newTestAPI(newFakeRepo(), newFakeCluster())
			a.Internal = okInternal{caller: CallerOps}
			a.NodeControl = control

			w := do(a.InternalHandler(), "POST", "/api/v1/internal/host-tasks", tc.body, jsonHeader)
			if w.Code != tc.want {
				t.Fatalf("start = %d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if started := control.starts == 1; started != (tc.want == http.StatusAccepted) {
				t.Errorf("%d tasks started", control.starts)
			}
		})
	}
}
