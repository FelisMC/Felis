package api

import (
	"errors"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCancelStopIsRefusedOnceTheStopHasBegun(t *testing.T) {
	noticed := metav1.NewTime(lockNow)
	for _, tc := range []struct {
		name     string
		status   v1alpha1.MinecraftServerStatus
		wantCode string
		want     v1alpha1.DesiredState
	}{
		{"counting down", v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseRunning, StopNoticeAt: &noticed}, "", v1alpha1.DesiredRunning},
		{"saving the world", v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopping}, "stop_underway", v1alpha1.DesiredStopped},
		{"stopped", v1alpha1.MinecraftServerStatus{Phase: v1alpha1.PhaseStopped}, "stop_underway", v1alpha1.DesiredStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := stoppedServer()
			server.Status = tc.status
			k, c := lockCluster(t, server)

			err := k.CancelStop(t.Context(), "survival")
			var refused *apiError
			code := ""
			if errors.As(err, &refused) {
				code = refused.code
			} else if err != nil {
				t.Fatalf("CancelStop: %v", err)
			}
			if code != tc.wantCode {
				t.Errorf("code = %q, want %q", code, tc.wantCode)
			}
			if _, desired := annotations(t, c); desired != tc.want {
				t.Errorf("desiredState = %s, want %s", desired, tc.want)
			}
		})
	}
}
