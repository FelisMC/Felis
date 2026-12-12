package platform

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/yaml"
)

func TestChartMultiNodeMode(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI must provide helm to check the chart's multi-node mode")
		}
		t.Skip("helm is not installed")
	}
	render := func(set ...string) ([]byte, error) {
		args := []string{"template", "felis", "../../charts/felis", "--namespace", "felis"}
		for _, s := range set {
			args = append(args, "--set", s)
		}
		return exec.Command(helm, args...).Output()
	}
	if _, err := render("distributed.enabled=true", "backups.enabled=false"); err == nil {
		t.Error("multi-node mode rendered without the archive volume its backups and moves go through")
	}
	out, err := render("distributed.enabled=true", "cronjobs.offsite.enabled=false")
	if err != nil {
		t.Fatalf("helm template: %v", err)
	}
	deployments := map[string]*appsv1.Deployment{}
	secrets := map[string]bool{}
	var svc *corev1.Service
	var policy *networkingv1.NetworkPolicy
	for _, doc := range strings.Split(string(out), "\n---") {
		var meta struct{ Kind string }
		if yaml.Unmarshal([]byte(doc), &meta) != nil {
			continue
		}
		switch meta.Kind {
		case "Deployment":
			var d appsv1.Deployment
			if yaml.Unmarshal([]byte(doc), &d) == nil {
				deployments[d.Name] = &d
			}
		case "Secret":
			var s corev1.Secret
			if yaml.Unmarshal([]byte(doc), &s) == nil {
				secrets[s.Namespace+"/"+s.Name] = true
			}
		case "Service":
			var s corev1.Service
			if yaml.Unmarshal([]byte(doc), &s) == nil && s.Name == ArchiveName {
				svc = &s
			}
		case "NetworkPolicy":
			var p networkingv1.NetworkPolicy
			if yaml.Unmarshal([]byte(doc), &p) == nil && p.Name == ArchiveName {
				policy = &p
			}
		}
	}
	api, operator := deployments["felis-api"], deployments["felis-operator"]
	if api == nil || operator == nil || svc == nil || policy == nil {
		t.Fatalf("api %v, operator %v, archive Service %v, archive policy %v: want all four", api != nil, operator != nil, svc != nil, policy != nil)
	}
	for _, d := range []*appsv1.Deployment{api, operator} {
		env := map[string]corev1.EnvVar{}
		for _, e := range d.Spec.Template.Spec.Containers[0].Env {
			env[e.Name] = e
		}
		if env["FELIS_DISTRIBUTED"].Value != "true" {
			t.Errorf("%s does not run in multi-node mode", d.Name)
		}
		if ref := env["FELIS_CONTROLLER_NODE"].ValueFrom; ref == nil || ref.FieldRef == nil || ref.FieldRef.FieldPath != "spec.nodeName" {
			t.Errorf("%s does not name the controller node it runs on: %+v", d.Name, env["FELIS_CONTROLLER_NODE"])
		}
		if d != api {
			continue
		}
		if url := fmt.Sprintf("http://%s.%s.svc:%d", svc.Name, svc.Namespace, svc.Spec.Ports[0].Port); env["FELIS_ARCHIVE_URL"].Value != url {
			t.Errorf("the API reaches archives at %q, want the archive Service at %s", env["FELIS_ARCHIVE_URL"].Value, url)
		}
		if ref := env["FELIS_ARCHIVE_KEY"].ValueFrom; ref == nil || ref.SecretKeyRef == nil || !secrets[d.Namespace+"/"+ref.SecretKeyRef.Name] {
			t.Errorf("the API's archive key %+v names no Secret in %s", env["FELIS_ARCHIVE_KEY"].ValueFrom, d.Namespace)
		}
	}
	labels := api.Spec.Template.Labels
	admitted := false
	for _, rule := range policy.Spec.Ingress {
		for _, peer := range rule.From {
			if peer.NamespaceSelector == nil || peer.NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != api.Namespace || peer.PodSelector == nil {
				continue
			}
			match := true
			for k, v := range peer.PodSelector.MatchLabels {
				match = match && labels[k] == v
			}
			admitted = admitted || match
		}
	}
	if !admitted {
		t.Error("the archive service refuses the API, which reads receipts and archives through it")
	}
}
