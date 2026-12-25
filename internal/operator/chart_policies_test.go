package operator

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/platform"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/yaml"
)

// RenderChartPolicies renders the chart's NetworkPolicies, each set given as a helm --set value.
func RenderChartPolicies(t *testing.T, sets ...string) map[string]networkingv1.NetworkPolicy {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI must provide helm to check the chart's network policies")
		}
		t.Skip("helm is not installed")
	}
	args := []string{"template", "felis", "../../charts/felis", "--namespace", "felis", "--set", "domain=example.com"}
	for _, s := range sets {
		args = append(args, "--set", s)
	}
	out, err := exec.Command(helm, args...).Output()
	if err != nil {
		t.Fatalf("helm template: %v", err)
	}
	policies := map[string]networkingv1.NetworkPolicy{}
	for _, doc := range strings.Split(string(out), "\n---") {
		var np networkingv1.NetworkPolicy
		if yaml.Unmarshal([]byte(doc), &np) == nil && np.Kind == "NetworkPolicy" {
			policies[np.Name] = np
		}
	}
	return policies
}

func TestSwitchingTheAccessMethodAdmitsTheSameCallersAsTheChart(t *testing.T) {
	for mode, switched := range map[string]*networkingv1.NetworkPolicy{
		"local":      platform.APIInternalIngressPolicy(platform.Params{}),
		"cloudflare": platform.APICloudflaredIngressPolicy(platform.Params{}),
	} {
		installed, ok := RenderChartPolicies(t, "access.mode="+mode)[switched.Name]
		if !ok {
			t.Errorf("the chart renders no %s in %s mode", switched.Name, mode)
			continue
		}
		if !equality.Semantic.DeepEqual(switched.Spec, installed.Spec) {
			t.Errorf("%s after a switch = %+v, the chart installs %+v", switched.Name, switched.Spec, installed.Spec)
		}
	}
}

func TestChartGamePoliciesSelectOperatorPods(t *testing.T) {
	policies := RenderChartPolicies(t)
	user := &v1alpha1.MinecraftServer{}
	user.Name = "survival"
	login := &v1alpha1.MinecraftServer{}
	login.Name = naming.SystemLoginServer
	login.Labels = map[string]string{v1alpha1.LabelSystemRole: naming.SystemLoginServer}

	cases := []struct {
		policy      string
		server      *v1alpha1.MinecraftServer
		ingressPort int32
	}{
		{"felis-allow-rcon-from-control-plane", user, rconPort(user)},
		{"felis-allow-game-from-velocity", user, GamePort},
		{"felis-server-egress", user, 0},
		{"felis-login-to-internal-api", login, 0},
	}
	for _, c := range cases {
		np, ok := policies[c.policy]
		if !ok {
			t.Errorf("the chart renders no %s", c.policy)
			continue
		}
		sts, err := buildStatefulSet(c.server, 1, podOptions{FelisImage: "felis:test"})
		if err != nil {
			t.Fatalf("buildStatefulSet: %v", err)
		}
		sel, err := metav1.LabelSelectorAsSelector(&np.Spec.PodSelector)
		if err != nil {
			t.Fatalf("%s selector: %v", c.policy, err)
		}
		if !sel.Matches(labels.Set(sts.Spec.Template.Labels)) {
			t.Errorf("%s selects %s, which misses the game pod labels %v", c.policy, sel, sts.Spec.Template.Labels)
		}
		if c.ingressPort == 0 {
			continue
		}
		if len(np.Spec.Ingress) != 1 || len(np.Spec.Ingress[0].Ports) != 1 || np.Spec.Ingress[0].Ports[0].Port.IntVal != c.ingressPort {
			t.Errorf("%s ingress = %+v, want only port %d", c.policy, np.Spec.Ingress, c.ingressPort)
		}
	}
}
