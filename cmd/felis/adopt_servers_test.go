package main

import (
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestARecoveryKeepsTheRowsOfRebuiltServers(t *testing.T) {
	created := time.Unix(1_800_000_000, 0)
	server := func(name, manager string) v1alpha1.MinecraftServer {
		return v1alpha1.MinecraftServer{ObjectMeta: metav1.ObjectMeta{
			Name: name, CreationTimestamp: metav1.NewTime(created), ManagedFields: []metav1.ManagedFieldsEntry{{Manager: manager}, {Manager: "felis"}},
		}}
	}
	times := creationTimes([]v1alpha1.MinecraftServer{
		server("survival", "felis"), server("rebuilt", "felis-restore-host"), server(naming.SystemLobbyServer, "felis"),
	})
	if len(times) != 1 || !times["survival"].Equal(created) {
		t.Fatalf("creation times = %v, want only that of survival", times)
	}
}
