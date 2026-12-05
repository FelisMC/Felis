//go:build k8sint

// Package k8sint connects tests to the cluster named by FELIS_TEST_KUBECONFIG, where the Felis chart is installed in FELIS_TEST_NAMESPACE.
package k8sint

import (
	"os"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Namespace is the chart's release namespace.
func Namespace() string {
	if ns := os.Getenv("FELIS_TEST_NAMESPACE"); ns != "" {
		return ns
	}
	return "felis"
}

// ServiceAccount is the user name the release's service account authenticates as.
func ServiceAccount(name string) string {
	return "system:serviceaccount:" + Namespace() + ":" + name
}

// As returns a client that acts as user, or as the kubeconfig's own user when user is empty, and only dry-runs its writes.
func As(t testing.TB, user string, groups ...string) client.Client {
	t.Helper()
	path := os.Getenv("FELIS_TEST_KUBECONFIG")
	if path == "" {
		t.Fatal("FELIS_TEST_KUBECONFIG must name a kubeconfig for a cluster with the Felis chart installed")
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	if user != "" {
		cfg.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: append(groups, "system:authenticated")}
	}
	cl, err := client.New(cfg, client.Options{Scheme: scheme.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	return client.NewDryRunClient(cl)
}

// AsServiceAccount acts as the release's service account name.
func AsServiceAccount(t testing.TB, name string) client.Client {
	return As(t, ServiceAccount(name), "system:serviceaccounts", "system:serviceaccounts:"+Namespace())
}

// DeniedBy reports whether err is the release's admission policy named policy refusing the request.
func DeniedBy(err error, policy string) bool {
	return err != nil && strings.Contains(err.Error(), "ValidatingAdmissionPolicy '"+policy+"-"+Namespace()+"'")
}
