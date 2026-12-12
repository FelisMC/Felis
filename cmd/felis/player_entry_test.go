package main

import (
	"context"
	"io"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const restartedAt = "felis.lolicon.best/restartedAt"

func playerEntryClient(t *testing.T) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	proxy := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: platform.DefaultControlNamespace, Name: platform.VelocityName}}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(proxy).Build()
}

func TestPlayerEntryFollowsTheChartImagesAndTheConsoleNames(t *testing.T) {
	ctx := context.Background()
	ns := platform.DefaultControlNamespace
	cl := playerEntryClient(t)
	cfg := &config.Config{
		K8s:      config.K8sConfig{Namespace: "minecraft"},
		Server:   config.ServerConfig{RootDomain: "example.com"},
		Velocity: config.VelocityConfig{LoginImage: "registry.example/login:1", LobbyImage: "registry.example/lobby:1"},
	}
	sync := func() {
		t.Helper()
		if err := syncPlayerEntry(ctx, cl, cfg, ns, 30443, io.Discard); err != nil {
			t.Fatalf("syncPlayerEntry: %v", err)
		}
	}
	image := func(name string) string {
		t.Helper()
		var ms v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: name}, &ms); err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		return ms.Spec.Image
	}
	link := func() map[string]string {
		t.Helper()
		var cm corev1.ConfigMap
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: velocityLinkConfigMap}, &cm); err != nil {
			t.Fatalf("get the proxy link: %v", err)
		}
		return cm.Data
	}
	// takeRestart reports whether the proxy was restarted since the last call.
	takeRestart := func() bool {
		t.Helper()
		var dep appsv1.Deployment
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.VelocityName}, &dep); err != nil {
			t.Fatal(err)
		}
		restarted := dep.Spec.Template.Annotations[restartedAt] != ""
		delete(dep.Spec.Template.Annotations, restartedAt)
		if err := cl.Update(ctx, &dep); err != nil {
			t.Fatal(err)
		}
		return restarted
	}

	sync()
	if image(naming.SystemLoginServer) != "registry.example/login:1" || image(naming.SystemLobbyServer) != "registry.example/lobby:1" {
		t.Fatalf("a fresh install has login %q and lobby %q", image(naming.SystemLoginServer), image(naming.SystemLobbyServer))
	}
	if got := link(); got["FELIS_ROOT_DOMAIN"] != "example.com" || got["FELIS_PANEL_HOSTNAME"] != "console.example.com" ||
		got["FELIS_ADMIN_HOSTNAME"] != "op.console.example.com" || got["FELIS_PANEL_PORT"] != "30443" || got["FELIS_LOBBY_SERVER"] != "lobby" {
		t.Fatalf("the proxy reads %v", got)
	}
	if !takeRestart() {
		t.Fatal("the proxy was not restarted to read its first console names")
	}

	sync()
	if takeRestart() {
		t.Fatal("the proxy was restarted although nothing changed")
	}

	cfg.Server.RootDomain = "new.example"
	cfg.Velocity.LoginImage = "registry.example/login:2"
	sync()
	if image(naming.SystemLoginServer) != "registry.example/login:2" {
		t.Fatalf("after an upgrade the login space runs %q", image(naming.SystemLoginServer))
	}
	if got := link()["FELIS_ROOT_DOMAIN"]; got != "new.example" || !takeRestart() {
		t.Fatalf("after a domain change the proxy reads %q and restarted=false", got)
	}

	setImage := func(name, img string, keepRecord bool) {
		t.Helper()
		var ms v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "minecraft", Name: name}, &ms); err != nil {
			t.Fatal(err)
		}
		ms.Spec.Image = img
		if !keepRecord {
			delete(ms.Annotations, annotationShippedImage)
		}
		if err := cl.Update(ctx, &ms); err != nil {
			t.Fatal(err)
		}
	}
	setImage(naming.SystemLobbyServer, "registry.example/lobby:mine", true)
	setImage(naming.SystemLoginServer, "custom.example/login:1", false)
	cfg.Velocity.LoginImage = "registry.example/login:3"
	cfg.Velocity.LobbyImage = "registry.example/lobby:3"
	sync()
	if got := image(naming.SystemLobbyServer); got != "registry.example/lobby:mine" {
		t.Fatalf("a lobby image chosen in the panel became %q after a restart", got)
	}
	if got := image(naming.SystemLoginServer); got != "custom.example/login:1" {
		t.Fatalf("an older install's custom login image became %q after a restart", got)
	}

	setImage(naming.SystemLobbyServer, "registry.example/lobby:2", false)
	sync()
	if got := image(naming.SystemLobbyServer); got != "registry.example/lobby:3" {
		t.Fatalf("an older install's shipped lobby image stayed at %q", got)
	}
}

func TestPlayerEntryStaysAwayWithoutAProxy(t *testing.T) {
	ctx := context.Background()
	cl := playerEntryClient(t)
	cfg := &config.Config{K8s: config.K8sConfig{Namespace: "minecraft"}, Server: config.ServerConfig{RootDomain: "example.com"}}
	if err := syncPlayerEntry(ctx, cl, cfg, platform.DefaultControlNamespace, 0, io.Discard); err != nil {
		t.Fatal(err)
	}
	var servers v1alpha1.MinecraftServerList
	if err := cl.List(ctx, &servers); err != nil || len(servers.Items) != 0 {
		t.Fatalf("servers = %d (err %v), want none", len(servers.Items), err)
	}
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: velocityLinkConfigMap}, &cm); !apierrors.IsNotFound(err) {
		t.Fatalf("proxy link: %v, want none", err)
	}
}
