package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// annotationSettledType holds the Service type felis-api last accepted; the chart does not know it, so a rollback keeps it.
const annotationSettledType = v1alpha1.GroupName + "/settled-type"

// keepPanelSettings puts back the access method and backup time chosen in the panel after `helm rollback` or a reinstall, which apply other ones.
func (c *inClusterNodeControl) keepPanelSettings(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return errors.Join(c.keepAccess(ctx), c.keepBackupSchedule(ctx))
}

func (c *inClusterNodeControl) keepAccess(ctx context.Context) error {
	var svc corev1.Service
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.SAAPI}, &svc); err != nil {
		return fmt.Errorf("read Service %s: %w", platform.SAAPI, err)
	}
	cfg, _, err := c.loadClusterConfig(ctx)
	if err != nil {
		return err
	}
	kept, lost, err := c.keptTunnel(ctx, cfg.Auth)
	if err != nil {
		return err
	}
	// A reinstall makes the Service anew, without the annotation, and opens the panel port of a kept tunnel.
	reinstalled := kept && svc.Annotations[annotationSettledType] == ""
	if lost || rolledBackAccess(&svc, cfg.Auth, reinstalled) {
		return c.restoreAccess(ctx, cfg)
	}
	current := string(svc.Spec.Type)
	if svc.Annotations[annotationSettledType] == current {
		return nil
	}
	metav1.SetMetaDataAnnotation(&svc.ObjectMeta, annotationSettledType, current)
	return c.cl.Update(ctx, &svc)
}

// keptTunnel reports whether the panel's tunnel has its token, and whether its connector is lost, as an uninstall leaves it.
func (c *inClusterNodeControl) keptTunnel(ctx context.Context, auth config.AuthConfig) (kept, lost bool, err error) {
	if auth.AccessJWTAud == "" {
		return false, false, nil
	}
	var token corev1.Secret
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredSecretName}, &token); err != nil {
		return false, false, client.IgnoreNotFound(err)
	}
	var connector appsv1.Deployment
	err = c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredName}, &connector)
	return true, apierrors.IsNotFound(err), client.IgnoreNotFound(err)
}

// rolledBackAccess reports whether Helm, and not a person, moved the Service away from the type felis.toml asks for.
func rolledBackAccess(svc *corev1.Service, auth config.AuthConfig, reinstalled bool) bool {
	want := accessServiceType(auth)
	settled := svc.Annotations[annotationSettledType] == string(want)
	return svc.Spec.Type != want && (settled || reinstalled) && helmSetServiceType(svc)
}

// helmSetServiceType reports whether Helm made the last change to the Service type, which the API server records as field ownership.
func helmSetServiceType(svc *corev1.Service) bool {
	byHelm := false
	for _, entry := range svc.ManagedFields {
		if !ownsServiceType(entry) {
			continue
		}
		if !strings.HasPrefix(entry.Manager, "helm") {
			return false
		}
		byHelm = true
	}
	return byHelm
}

func ownsServiceType(entry metav1.ManagedFieldsEntry) bool {
	raw, err := json.Marshal(entry.FieldsV1)
	if err != nil {
		return false
	}
	var fields struct {
		Spec map[string]json.RawMessage `json:"f:spec"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return false
	}
	_, owns := fields.Spec["f:type"]
	return owns
}

func accessServiceType(auth config.AuthConfig) corev1.ServiceType {
	if auth.AccessJWTAud != "" {
		return corev1.ServiceTypeClusterIP
	}
	return corev1.ServiceTypeNodePort
}

func (c *inClusterNodeControl) restoreAccess(ctx context.Context, cfg *config.Config) error {
	c.mu.Lock()
	c.loadKeptTasksLocked(ctx)
	free := c.takePlaceLocked(nodecontrol.ActionConnectionConfigure)
	c.mu.Unlock()
	if !free {
		return nil
	}
	defer c.release(nodecontrol.ActionConnectionConfigure)
	if accessServiceType(cfg.Auth) == corev1.ServiceTypeClusterIP {
		return c.restoreTunnelAccess(ctx, cfg)
	}
	return c.restoreDirectAccess(ctx, cfg)
}

func (c *inClusterNodeControl) restoreDirectAccess(ctx context.Context, cfg *config.Config) error {
	if err := c.applyObject(ctx, platform.APIInternalIngressPolicy(c.accessParams(cfg))); err != nil {
		return fmt.Errorf("apply API ingress policy: %w", err)
	}
	if err := c.setAPIServiceType(ctx, corev1.ServiceTypeNodePort); err != nil {
		return err
	}
	return c.removeCloudflared(ctx)
}

// restoreTunnelAccess leaves the panel port open until the connector is connected, so the panel stays reachable meanwhile.
func (c *inClusterNodeControl) restoreTunnelAccess(ctx context.Context, cfg *config.Config) error {
	connected, err := c.tunnelConnected(ctx, cfg)
	if err != nil {
		return err
	}
	if !connected {
		return fmt.Errorf("the tunnel connector is not connected to Cloudflare yet; port %d is closed once it is, if it is open", setupPanelNodePort())
	}
	return c.closeDirect(ctx)
}

// tunnelConnected deploys the connector again when a rollback or uninstall removed it.
func (c *inClusterNodeControl) tunnelConnected(ctx context.Context, cfg *config.Config) (bool, error) {
	var connector appsv1.Deployment
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredName}, &connector)
	if err == nil {
		return rolledOut(&connector), nil
	}
	if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("read the tunnel connector: %w", err)
	}
	_, tok, err := c.tunnelSecret(ctx, &connector)
	if err != nil {
		return false, err
	}
	return false, c.deployTunnel(ctx, cfg, string(tok))
}

func (c *inClusterNodeControl) keepBackupSchedule(ctx context.Context) error {
	if c.dbCronJob == "" {
		return nil
	}
	var settings corev1.ConfigMap
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: hostSettingsConfigMap}, &settings); err != nil {
		return client.IgnoreNotFound(err)
	}
	schedule := settings.Data[hostSettingsScheduleKey]
	if schedule == "" {
		return nil
	}
	var cj batchv1.CronJob
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: c.dbCronJob}, &cj); err != nil {
		return fmt.Errorf("read CronJob %s: %w", c.dbCronJob, err)
	}
	if cj.Spec.Schedule == schedule {
		return nil
	}
	cj.Spec.Schedule = schedule
	metav1.SetMetaDataAnnotation(&cj.ObjectMeta, panelScheduleAnnotation, "true")
	return c.cl.Update(ctx, &cj)
}
