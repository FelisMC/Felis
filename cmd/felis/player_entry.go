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
	envCustomLoginImage   = "FELIS_CUSTOM_LOGIN_IMAGE"
	envLobbyImage         = "FELIS_LOBBY_IMAGE"
	envAdminHostname      = "FELIS_ADMIN_HOSTNAME"
	velocityLinkConfigMap = "felis-velocity-link"
)

// applyGameImageEnv takes the login and lobby images from the chart, because the panel-owned felis.toml keeps those of the first install.
func applyGameImageEnv(v *config.VelocityConfig, getenv func(string) string) {
	if img := getenv(envLoginImage); img != "" {
		v.LoginImage = img
		if v.GameVersion == "" && getenv(envCustomLoginImage) == "" {
			v.GameVersion = felis.ShippedGameVersion
		}
	}
	if img := getenv(envLobbyImage); img != "" {
		v.LobbyImage = img
	}
}

const playerEntryRetry = time.Minute

// keepPlayerEntry runs syncPlayerEntry when this replica takes the lease and retries until one pass succeeds.
func keepPlayerEntry(ctx context.Context, cl client.Client, cfg *config.Config, stderr io.Writer) {
	ns := platform.ControlNamespace()
	for {
		var log strings.Builder
		err := syncPlayerEntry(ctx, cl, cfg, ns, &log)
		if err == nil {
			fmt.Fprintf(stderr, "felis api: player entry checked\n%s", log.String())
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
func syncPlayerEntry(ctx context.Context, cl client.Client, cfg *config.Config, controlNS string, out io.Writer) error {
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
	port, err := livePanelPort(ctx, cl, controlNS, cfg.Auth)
	if err != nil {
		outcomes = append(outcomes, systemServerOutcome{name: "proxy", err: err})
	} else {
		outcomes = append(outcomes, syncVelocityLink(ctx, cl, controlNS, velocityLink(cfg, port)))
	}
	return writeOutcomes(out, outcomes)
}

// annotationShippedImage records the image Felis last put a system server on, telling it apart from one chosen in the panel.
const annotationShippedImage = v1alpha1.GroupName + "/shipped-image"

// followsShippedImage is false while the server runs an image chosen in the panel; server software lacks the Felis plugins and never counts as one.
func followsShippedImage(ms *v1alpha1.MinecraftServer, image string) bool {
	if ms.Spec.Software != nil || runsImage(ms, image) {
		return true
	}
	if shipped, ok := ms.Annotations[annotationShippedImage]; ok {
		return runsImage(ms, shipped)
	}
	return imageRepository(ms.Spec.Image) == imageRepository(image)
}

// runsImage also accepts the digest the panel adds to an image chosen there.
func runsImage(ms *v1alpha1.MinecraftServer, image string) bool {
	return ms.Spec.Image == image || strings.HasPrefix(ms.Spec.Image, image+"@")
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
	for _, s := range []struct{ name, image string }{{naming.SystemLoginServer, images.login}, {naming.SystemLobbyServer, images.lobby}} {
		name, image := s.name, s.image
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
		moved, kept := false, false
		_, err := patchOnConflictRetry(ctx, cl, &ms, func() bool {
			moved, kept = false, !followsShippedImage(&ms, image)
			onImage := ms.Spec.Image == image && ms.Spec.Software == nil
			if kept || (onImage && ms.Annotations[annotationShippedImage] == image) {
				return false
			}
			moved = !onImage
			ms.Spec.Image, ms.Spec.Software = image, nil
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
		case kept:
			out = append(out, systemServerOutcome{name: name, available: true,
				skipped: fmt.Sprintf("stays on %s, chosen in the panel; the configured image is %s", ms.Spec.Image, image)})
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

func checkVelocityLink(ctx context.Context, cl client.Client, ns string, want domainNames, add addCheck) {
	var cm corev1.ConfigMap
	err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: velocityLinkConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		add(checkAbsent, "proxy", "this install runs no proxy")
		return
	}
	if err != nil {
		add(checkFail, "proxy", "%v", err)
		return
	}
	got := domainNames{root: cm.Data[envRootDomain], panel: cm.Data[envPanelHostname], admin: cm.Data[envAdminHostname]}
	if got != want {
		add(checkFail, "proxy", "it has %s: felis-api hands it the new names once it has restarted", namesDetail(got))
		return
	}
	if cm.Annotations[annotationRestartPending] != "" {
		add(checkFail, "proxy", "it has not restarted with these names yet; run sudo felis converge")
		return
	}
	add(checkOK, "proxy", "on the names")
}

// annotationRestartPending marks names the proxy has not been restarted with yet.
const annotationRestartPending = v1alpha1.GroupName + "/restart-pending"

// syncVelocityLink stores the proxy's environment and restarts the proxy when it changed, since Velocity reads it only at start.
func syncVelocityLink(ctx context.Context, cl client.Client, ns string, data map[string]string) systemServerOutcome {
	const name = "proxy"
	var cm corev1.ConfigMap
	err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: velocityLinkConfigMap}, &cm)
	switch {
	case apierrors.IsNotFound(err):
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns, Name: velocityLinkConfigMap,
				Annotations: map[string]string{annotationRestartPending: "true"},
			},
			Data: data,
		}
		err = cl.Create(ctx, &cm)
	case err != nil:
		return systemServerOutcome{name: name, err: fmt.Errorf("read the console names: %w", err)}
	case maps.Equal(cm.Data, data) && cm.Annotations[annotationRestartPending] == "":
		return systemServerOutcome{name: name, available: true, skipped: "already on the console names"}
	default:
		if cm.Annotations == nil {
			cm.Annotations = map[string]string{}
		}
		cm.Annotations[annotationRestartPending] = "true"
		cm.Data = data
		err = cl.Update(ctx, &cm)
	}
	if err != nil {
		return systemServerOutcome{name: name, err: fmt.Errorf("store the console names: %w", err)}
	}
	if err := restartWorkload(ctx, cl, ns, platform.VelocityName); err != nil && !apierrors.IsNotFound(err) {
		return systemServerOutcome{name: name, err: fmt.Errorf("restart: %w", err)}
	}
	delete(cm.Annotations, annotationRestartPending)
	if err := cl.Update(ctx, &cm); err != nil {
		return systemServerOutcome{name: name, err: fmt.Errorf("record the restart: %w", err)}
	}
	return systemServerOutcome{name: name, available: true, changes: []string{"console names", "restarted"}}
}

// restartWorkload rolls the pods of a Deployment, or of the DaemonSet the proxy runs as under controller HA.
func restartWorkload(ctx context.Context, cl client.Client, ns, name string) error {
	obj, tmpl, err := lookupWorkload(ctx, cl, ns, name)
	if err != nil {
		return err
	}
	stampRestart(tmpl)
	return cl.Update(ctx, obj)
}

// lookupWorkload finds name as a Deployment, or as the DaemonSet the proxy runs as under controller HA, with its pod template.
func lookupWorkload(ctx context.Context, cl client.Client, ns, name string) (client.Object, *corev1.PodTemplateSpec, error) {
	key := client.ObjectKey{Namespace: ns, Name: name}
	var dep appsv1.Deployment
	err := cl.Get(ctx, key, &dep)
	if err == nil {
		return &dep, &dep.Spec.Template, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, nil, err
	}
	var ds appsv1.DaemonSet
	if err := cl.Get(ctx, key, &ds); err != nil {
		return nil, nil, err
	}
	return &ds, &ds.Spec.Template, nil
}

func stampRestart(t *corev1.PodTemplateSpec) {
	if t.Annotations == nil {
		t.Annotations = map[string]string{}
	}
	t.Annotations["felis.lolicon.best/restartedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
}

// livePanelPort is the panel port players are sent to: the felis-api NodePort under direct access, none behind a proxy or tunnel.
func livePanelPort(ctx context.Context, cl client.Client, ns string, auth config.AuthConfig) (int, error) {
	if !auth.DirectAccess() {
		return 0, nil
	}
	var svc corev1.Service
	err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.SAAPI}, &svc)
	if apierrors.IsNotFound(err) {
		return setupPanelNodePort(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the felis-api Service: %w", err)
	}
	for _, p := range svc.Spec.Ports {
		if p.NodePort > 0 {
			return int(p.NodePort), nil
		}
	}
	return 0, nil
}
