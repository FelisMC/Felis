package platform

import (
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

func TestChartReaperCanArchiveAndDeleteWorlds(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI must provide helm to check the chart's reaper")
		}
		t.Skip("helm is not installed")
	}
	out, err := exec.Command(helm, "template", "felis", "../../charts/felis", "--namespace", "felis").Output()
	if err != nil {
		t.Fatalf("helm template: %v", err)
	}
	var role *rbacv1.Role
	var job *batchv1.CronJob
	var pv *corev1.PersistentVolume
	for _, doc := range strings.Split(string(out), "\n---") {
		var meta struct{ Kind string }
		if yaml.Unmarshal([]byte(doc), &meta) != nil {
			continue
		}
		switch meta.Kind {
		case "Role":
			var r rbacv1.Role
			if yaml.Unmarshal([]byte(doc), &r) == nil && r.Name == "felis-reaper" {
				role = &r
			}
		case "CronJob":
			var c batchv1.CronJob
			if yaml.Unmarshal([]byte(doc), &c) == nil && c.Name == "felis-reaper" {
				job = &c
			}
		case "PersistentVolume":
			var v corev1.PersistentVolume
			if yaml.Unmarshal([]byte(doc), &v) == nil {
				pv = &v
			}
		}
	}

	want := ReaperRole(Params{MinecraftNamespace: "minecraft"})
	if role == nil || role.Namespace != want.Namespace || !reflect.DeepEqual(role.Rules, want.Rules) {
		t.Errorf("chart reaper Role = %+v, want the rules the reaper uses: %+v", role, want.Rules)
	}
	if job == nil {
		t.Fatal("the chart renders no felis-reaper CronJob")
	}
	pod := job.Spec.JobTemplate.Spec.Template.Spec
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Error("the reaper pod gets no API token, so it cannot delete servers")
	}
	if !slices.Contains(pod.Containers[0].Args, "--worlds-root") {
		t.Errorf("reaper args = %v, want it to archive worlds from --worlds-root", pod.Containers[0].Args)
	}
	if pv == nil || pv.Spec.HostPath == nil || pv.Spec.HostPath.Path != "/var/lib/rancher/k3s/storage" {
		t.Errorf("worlds PV = %+v, want the k3s local-path data directory", pv)
	}
}
