package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"felis.lolicon.best/internal/nodecontrol"
)

// busyNodeControl refuses every task after running meanwhile.
type busyNodeControl struct {
	NodeControl
	meanwhile func()
}

func (c busyNodeControl) Start(context.Context, nodecontrol.Request, string) (nodecontrol.Task, error) {
	c.meanwhile()
	return nodecontrol.Task{}, nodecontrol.ErrBusy
}

func TestDefaultServerOfARefusedDomainChangeIsTakenBack(t *testing.T) {
	const (
		before = `{"useLobby":false,"mode":"domain","defaultServer":"creative","offlineAction":"wake","waitingSpace":"login"}`
		newer  = `{"useLobby":false,"mode":"domain","defaultServer":"skyblock","offlineAction":"wake","waitingSpace":"login"}`
		body   = `{"action":"domain-set","params":{"domain":"new.example","defaultServer":"survival"},"confirmMaintenance":true}`
	)
	for _, tc := range []struct {
		name  string
		saved string
		want  string
	}{
		{name: "nobody else saves", want: "creative"},
		{name: "another save in between", saved: newer, want: "skyblock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cluster := newFakeRepo(), newFakeCluster()
			for _, name := range []string{"creative", "survival", "skyblock"} {
				repo.byName[name] = &ServerRecord{Name: name}
				cluster.byName[name] = &ServerInfo{Name: name}
			}
			repo.settings[entryPolicyKey] = []byte(before)
			defaultServer := func() string {
				var p entryPolicy
				if err := json.Unmarshal(repo.settings[entryPolicyKey], &p); err != nil {
					t.Fatal(err)
				}
				return p.DefaultServer
			}
			a := newTestAPI(repo, cluster)
			a.Internal = okInternal{caller: CallerOps}
			a.NodeControl = busyNodeControl{meanwhile: func() {
				if got := defaultServer(); got != "survival" {
					t.Errorf("default server when the task starts = %q, want survival", got)
				}
				if tc.saved != "" {
					repo.settings[entryPolicyKey] = []byte(tc.saved)
				}
			}}

			w := do(a.InternalHandler(), "POST", "/api/v1/internal/host-tasks", body, jsonHeader)
			if w.Code != http.StatusConflict {
				t.Fatalf("start = %d %s, want 409", w.Code, w.Body.String())
			}
			if got := defaultServer(); got != tc.want {
				t.Errorf("default server after the refusal = %q, want %q", got, tc.want)
			}
		})
	}
}
