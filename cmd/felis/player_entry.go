package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"strconv"
	"strings"
	"time"

	felis "felis.lolicon.best"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	envLoginImage         = "FELIS_LOGIN_IMAGE"
	envLobbyImage         = "FELIS_LOBBY_IMAGE"
	envAdminHostname      = "FELIS_ADMIN_HOSTNAME"
	velocityLinkConfigMap = "felis-velocity-link"
)

// applyGameImageEnv takes the login and lobby images from the chart, because the panel-owned felis.toml keeps those of the first install.
func applyGameImageEnv(v *config.VelocityConfig, getenv func(string) string) {
	if img := getenv(envLoginImage); img != "" {
		v.LoginImage = img
		if v.GameVersion == "" {
			v.GameVersion = felis.ShippedGameVersion()
		}
	}
	if img := getenv(envLobbyImage); img != "" {
		v.LobbyImage = img
	}
}

const playerEntryRetry = time.Minute

// keepPlayerEntry runs syncPlayerEntry when this replica takes the lease and retries until one pass succeeds.
func keepPlayerEntry(ctx context.Context, cl client.Client, cfg *config.Config, stderr io.Writer) {
	ns := podNamespace()
	for {
		var log strings.Builder
		err := syncPlayerEntry(ctx, cl, cfg, ns, livePanelPort(ctx, cl, ns, cfg.Auth), &log)
		if err == nil {
			return
		}
		fmt.Fprintf(stderr, "felis api: player entry: %v; retrying in %s\n%s", err, playerEntryRetry, log.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(playerEntryRetry):
		}
	}
}

// syncPlayerEntry creates or repairs the login space and lobby, moves them to the configured images and hands the proxy the console names.
func syncPlayerEntry(ctx context.Context, cl client.Client, cfg *config.Config, controlNS string, panelPort int, out io.Writer) error {
	if cfg.Velocity.LoginImage == "" {
		fmt.Fprintln(out, "This install runs no proxy, so it has no login space or lobby.")
		return nil
	}
	ns := cfg.K8s.Namespace
	images := systemImagesFrom(cfg.Velocity)
	images.storageClass = os.Getenv("FELIS_SYSTEM_STORAGE_CLASS")
	outcomes := convergeSystemServers(ctx, cl, ns, images,
		platform.InternalAPIBaseURL(controlNS), cfg.Server.RootDomain,
		defaultPanelHostname(cfg.Server.RootDomain, cfg.Auth.PanelHostname))
	outcomes = append(outcomes, followSystemImages(ctx, cl, ns, images)...)
	outcomes = append(outcomes, syncVelocityLink(ctx, cl, controlNS, velocityLink(cfg, panelPort)))
	return writeOutcomes(out, outcomes)
}

// annotationShippedImage records the image Felis last put a system server on, telling it apart from one chosen in the panel.
const annotationShippedImage = v1alpha1.GroupName + "/shipped-image"

// followsShippedImage is false once someone moved the server off the image Felis last put it on.
func followsShippedImage(ms *v1alpha1.MinecraftServer, image string) bool {
	if shipped, ok := ms.Annotations[annotationShippedImage]; ok {
		return ms.Spec.Image == shipped
	}
	return imageRepository(ms.Spec.Image) == imageRepository(image)
}

func imageRepository(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return ref
}

// followSystemImages moves system servers still on a shipped image to the images this release ships.
func followSystemImages(ctx context.Context, cl client.Client, ns string, images systemImages) []systemServerOutcome {
	var out []systemServerOutcome
	for _, s := range [][2]string{{naming.SystemLoginServer, images.login}, {naming.SystemLobbyServer, images.lobby}} {
		name, image := s[0], s[1]
		if image == "" {
			continue
		}
		var ms v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &ms); err != nil {
			if !apierrors.IsNotFound(err) {
				out = append(out, systemServerOutcome{name: name, err: err})
			}
			continue
		}
		if ms.Labels[v1alpha1.LabelSystemRole] != name {
			continue
		}
		moved := false
		_, err := patchOnConflictRetry(ctx, cl, &ms, func() bool {
			moved = false
			if !followsShippedImage(&ms, image) || (ms.Spec.Image == image && ms.Annotations[annotationShippedImage] == image) {
				return false
			}
			moved = ms.Spec.Image != image
			ms.Spec.Image = image
			if ms.Annotations == nil {
				ms.Annotations = map[string]string{}
			}
			ms.Annotations[annotationShippedImage] = image
			return true
		})
		switch {
		case err != nil:
			out = append(out, systemServerOutcome{name: name, err: fmt.Errorf("update image: %w", err)})
		case moved:
			out = append(out, systemServerOutcome{name: name, available: true, changes: []string{"spec.image " + image}})
		}
	}
	return out
}

// velocityLink is the environment felis-velocity reads its console names and lobby from.
func velocityLink(cfg *config.Config, panelPort int) map[string]string {
	lobby, port := "", ""
	if cfg.Velocity.LobbyImage != "" {
		lobby = naming.SystemLobbyServer
	}
	if panelPort != 0 {
		port = strconv.Itoa(panelPort)
	}
	return map[string]string{
		envRootDomain:      cfg.Server.RootDomain,
		envPanelHostname:   defaultPanelHostname(cfg.Server.RootDomain, cfg.Auth.PanelHostname),
		envAdminHostname:   defaultAdminHostname(cfg.Server.RootDomain, cfg.Auth.AdminHostname),
		"FELIS_PANEL_PORT": port,
		envLobbyServer:     lobby,
	}
}

// checkVelocityLink reports whether felis-velocity's console names match want.
func checkVelocityLink(ctx context.Context, cl client.Client, ns string, want domainNames, add func(status, surface, format string, a ...any)) {
	var cm corev1.ConfigMap
	switch err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: velocityLinkConfigMap}, &cm); {
	case apierrors.IsNotFound(err):
		add("-", "proxy", "this install runs no proxy")
	case err != nil:
		add("FAIL", "proxy", "%v", err)
	case cm.Data[envRootDomain] != want.root || cm.Data[envPanelHostname] != want.panel || cm.Data[envAdminHostname] != want.admin:
		add("FAIL", "proxy", "it has %s=%q, %s=%q: felis-api hands it the new names once it has restarted", envRootDomain, cm.Data[envRootDomain], envPanelHostname, cm.Data[envPanelHostname])
	default:
		add("ok", "proxy", "on the names")
	}
}

// syncVelocityLink stores the proxy's environment and restarts the proxy when it changed, since Velocity reads it only at start.
func syncVelocityLink(ctx context.Context, cl client.Client, ns string, data map[string]string) systemServerOutcome {
	const name = "proxy"
	var cm corev1.ConfigMap
	err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: velocityLinkConfigMap}, &cm)
	switch {
	case apierrors.IsNotFound(err):
		cm = corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: velocityLinkConfigMap}, Data: data}
		err = cl.Create(ctx, &cm)
	case err != nil:
	case maps.Equal(cm.Data, data):
		return systemServerOutcome{name: name, available: true, skipped: "already on the console names"}
	default:
		cm.Data = data
		err = cl.Update(ctx, &cm)
	}
	if err != nil {
		return systemServerOutcome{name: name, err: fmt.Errorf("store the console names: %w", err)}
	}
	if err := restartWorkload(ctx, cl, ns, platform.VelocityName); err != nil && !apierrors.IsNotFound(err) {
		return systemServerOutcome{name: name, err: fmt.Errorf("restart: %w", err)}
	}
	return systemServerOutcome{name: name, available: true, changes: []string{"console names", "restarted"}}
}

// restartWorkload rolls the pods of a Deployment, or of the DaemonSet the proxy runs as under controller HA.
func restartWorkload(ctx context.Context, cl client.Client, ns, name string) error {
	key := client.ObjectKey{Namespace: ns, Name: name}
	var dep appsv1.Deployment
	err := cl.Get(ctx, key, &dep)
	if err == nil {
		stampRestart(&dep.Spec.Template)
		return cl.Update(ctx, &dep)
	}
	var ds appsv1.DaemonSet
	if !apierrors.IsNotFound(err) || cl.Get(ctx, key, &ds) != nil {
		return err
	}
	stampRestart(&ds.Spec.Template)
	return cl.Update(ctx, &ds)
}

func stampRestart(t *corev1.PodTemplateSpec) {
	if t.Annotations == nil {
		t.Annotations = map[string]string{}
	}
	t.Annotations["felis.lolicon.best/restartedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
}

// livePanelPort is the panel port players are sent to: the felis-api NodePort under direct access, none behind a proxy or tunnel.
func livePanelPort(ctx context.Context, cl client.Client, ns string, auth config.AuthConfig) int {
	return panelLinkPort(auth, func() int {
		var svc corev1.Service
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.SAAPI}, &svc); err != nil {
			return setupPanelNodePort()
		}
		for _, p := range svc.Spec.Ports {
			if p.NodePort > 0 {
				return int(p.NodePort)
			}
		}
		return 0
	})
}
