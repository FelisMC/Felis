package operator_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestAProgramHoldsNoSecretOfThePlatformAndNoRightsOnTheNode(t *testing.T) {
	r, c := newReconciler(t, fakeProber{}, &v1alpha1.MinecraftServer{
		ObjectMeta: metav1.ObjectMeta{Name: "tunnel", Namespace: "minecraft", Generation: 1, UID: "uid-tunnel"},
		Spec: v1alpha1.MinecraftServerSpec{
			Subdomain: "tunnel", DesiredState: v1alpha1.DesiredRunning, Image: "docker.io/fatedier/frpc:v0.73.0",
			Storage: v1alpha1.StorageSpec{Size: "1Gi"},
			Program: &v1alpha1.ProgramSpec{CommandLine: "frpc -c frpc.toml", Mounts: []v1alpha1.ProgramMount{{Path: "/etc/frp", Source: "conf"}}},
		},
	})
	r.NodeLister = c
	reconcile(t, r, "tunnel")
	var sts appsv1.StatefulSet
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "minecraft", Name: "tunnel"}, &sts); err != nil {
		t.Fatal(err)
	}
	pod := sts.Spec.Template.Spec
	raw, err := json.Marshal(pod)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secret", "hostpath", `"hostnetwork":true`, `"hostpid":true`, `"privileged":true`} {
		if strings.Contains(strings.ToLower(string(raw)), forbidden) {
			t.Errorf("the program's Pod has %s: %s", forbidden, raw)
		}
	}
	if caps := pod.Containers[0].SecurityContext.Capabilities; caps == nil || len(caps.Add) != 0 || len(caps.Drop) == 0 {
		t.Errorf("the program's capabilities are %+v, want none added and raw sockets dropped", caps)
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Error("the program's Pod gets a token for the cluster")
	}
}
