package platform

import (
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/yaml"
)

func TestChartReaperArchivesThroughTheArchiveService(t *testing.T) {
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
	var svc *corev1.Service
	var archive *appsv1.Deployment
	var hostPaths []string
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
		case "Service":
			var s corev1.Service
			if yaml.Unmarshal([]byte(doc), &s) == nil && s.Name == ArchiveName {
				svc = &s
			}
		case "Deployment":
			var d appsv1.Deployment
			if yaml.Unmarshal([]byte(doc), &d) == nil && d.Name == ArchiveName {
				archive = &d
			}
		case "PersistentVolume":
			var v corev1.PersistentVolume
			if yaml.Unmarshal([]byte(doc), &v) == nil && v.Spec.HostPath != nil {
				hostPaths = append(hostPaths, v.Spec.HostPath.Path)
			}
		}
	}

	want := ReaperRole(Params{MinecraftNamespace: "minecraft", Distributed: true})
	if role == nil || role.Namespace != want.Namespace || !reflect.DeepEqual(role.Rules, want.Rules) {
		t.Errorf("chart reaper Role = %+v, want the rules an archiving reaper uses: %+v", role, want.Rules)
	}
	if len(hostPaths) != 0 {
		t.Errorf("the chart reads worlds from host paths %v, which misses every world on another node", hostPaths)
	}
	if job == nil || svc == nil || archive == nil {
		t.Fatalf("reaper %v, archive Service %v, archive Deployment %v: want all three", job != nil, svc != nil, archive != nil)
	}
	pod := job.Spec.JobTemplate.Spec.Template.Spec
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Error("the reaper pod gets no API token, so it cannot delete servers")
	}
	env := map[string]corev1.EnvVar{}
	for _, e := range pod.Containers[0].Env {
		env[e.Name] = e
	}
	if url := fmt.Sprintf("http://%s.%s.svc:%d", svc.Name, svc.Namespace, svc.Spec.Ports[0].Port); env["FELIS_ARCHIVE_URL"].Value != url {
		t.Errorf("the reaper uploads to %q, want the archive Service at %s", env["FELIS_ARCHIVE_URL"].Value, url)
	}
	if env["FELIS_IMAGE"].Value == "" {
		t.Error("the reaper has no image to run upload Jobs with")
	}
	served := archive.Spec.Template.Spec.Containers[0].Env[0].ValueFrom.SecretKeyRef
	signed := env["FELIS_ARCHIVE_KEY"].ValueFrom
	if signed == nil || signed.SecretKeyRef == nil || *signed.SecretKeyRef != *served || archive.Namespace != job.Namespace {
		t.Errorf("the reaper signs with %+v, the archive service checks %+v in %s", signed, served, archive.Namespace)
	}
}
