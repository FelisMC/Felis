package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// hostSettingsConfigMap holds the proxy heap set in the panel; the proxy reads it as FELIS_PANEL_XMX.
	hostSettingsConfigMap = "felis-host-settings"
	hostSettingsXmxKey    = "velocityXmx"
	// panelScheduleAnnotation marks a database backup schedule set in the panel, which the chart keeps on upgrade.
	panelScheduleAnnotation = "felis.lolicon.best/schedule-from-panel"
)

// applyHostSettings changes the daily database backup's time and count and the proxy's heap.
func (c *inClusterNodeControl) applyHostSettings(ctx context.Context, p map[string]string, stage func(string), out io.Writer) error {
	stage("configure")
	if (p["dbBackupTime"] != "" || p["dbBackupKeep"] != "") && c.dbCronJob == "" {
		return errors.New("the daily database backup is off: set cronjobs.dbBackup.enabled=true in the Helm values")
	}
	if hm := p["dbBackupTime"]; hm != "" {
		if err := c.setBackupTime(ctx, hm); err != nil {
			return fmt.Errorf("set the backup time: %w", err)
		}
		fmt.Fprintf(out, "The daily database backup runs at %s.\n", hm)
	}
	if keep := p["dbBackupKeep"]; keep != "" {
		cfg, sec, err := c.loadClusterConfig(ctx)
		if err != nil {
			return err
		}
		cfg.Database.BackupKeep, _ = strconv.Atoi(keep)
		if err := c.saveClusterConfig(ctx, sec, cfg); err != nil {
			return err
		}
		fmt.Fprintf(out, "The daily database backup keeps %s bundles from its next run.\n", keep)
	}
	if xmx := p["velocityXmx"]; xmx != "" {
		if err := c.setProxyHeap(ctx, xmx); err != nil {
			return fmt.Errorf("set the proxy heap: %w", err)
		}
		fmt.Fprintf(out, "The game proxy restarts with a %s heap.\n", xmx)
	}
	return nil
}

func (c *inClusterNodeControl) setBackupTime(ctx context.Context, hm string) error {
	h, m, _ := strings.Cut(hm, ":")
	hour, _ := strconv.Atoi(h)
	minute, _ := strconv.Atoi(m)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cj batchv1.CronJob
		if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: c.dbCronJob}, &cj); err != nil {
			return err
		}
		cj.Spec.Schedule = fmt.Sprintf("%d %d * * *", minute, hour)
		if cj.Annotations == nil {
			cj.Annotations = map[string]string{}
		}
		cj.Annotations[panelScheduleAnnotation] = "true"
		return c.cl.Update(ctx, &cj)
	})
}

func (c *inClusterNodeControl) setProxyHeap(ctx context.Context, xmx string) error {
	var cm corev1.ConfigMap
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: hostSettingsConfigMap}, &cm)
	switch {
	case apierrors.IsNotFound(err):
		cm = corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: c.controlNS, Name: hostSettingsConfigMap},
			Data:       map[string]string{hostSettingsXmxKey: xmx},
		}
		err = c.cl.Create(ctx, &cm)
	case err == nil:
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[hostSettingsXmxKey] = xmx
		err = c.cl.Update(ctx, &cm)
	}
	if err != nil {
		return err
	}
	return c.restartWorkload(ctx, platform.VelocityName)
}

// hostSettings is what the panel shows as the current host settings.
func (c *inClusterNodeControl) hostSettings(ctx context.Context, cfg *config.Config) hostSettingsView {
	v := hostSettingsView{DBBackupKeep: bundlesToKeep(cfg.Database, dbbackup.LabelDaily)}
	var cj batchv1.CronJob
	if c.dbCronJob != "" && c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: c.dbCronJob}, &cj) == nil {
		v.DBBackupTime = dailyScheduleTime(cj.Spec.Schedule)
	}
	var cm corev1.ConfigMap
	if c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: hostSettingsConfigMap}, &cm) == nil {
		v.VelocityXmx = cm.Data[hostSettingsXmxKey]
	}
	if v.VelocityXmx != "" {
		return v
	}
	if pod := proxyPodSpec(ctx, c.cl, c.controlNS); pod != nil {
		for _, ct := range pod.Containers {
			for _, e := range ct.Env {
				if e.Name == "VELOCITY_XMX" {
					v.VelocityXmx = e.Value
				}
			}
		}
	}
	return v
}

// proxyPodSpec is the game proxy's pod spec, which a DaemonSet carries under controller HA, or nil without a proxy.
func proxyPodSpec(ctx context.Context, cl client.Client, ns string) *corev1.PodSpec {
	key := client.ObjectKey{Namespace: ns, Name: platform.VelocityName}
	var dep appsv1.Deployment
	if cl.Get(ctx, key, &dep) == nil {
		return &dep.Spec.Template.Spec
	}
	var ds appsv1.DaemonSet
	if cl.Get(ctx, key, &ds) == nil {
		return &ds.Spec.Template.Spec
	}
	return nil
}

// dailyScheduleTime is the HH:MM of a once-a-day cron schedule such as "30 3 * * *", and empty for any other.
func dailyScheduleTime(schedule string) string {
	f := strings.Fields(schedule)
	if len(f) != 5 || f[2] != "*" || f[3] != "*" || f[4] != "*" {
		return ""
	}
	minute, errM := strconv.Atoi(f[0])
	hour, errH := strconv.Atoi(f[1])
	if errM != nil || errH != nil || minute < 0 || minute > 59 || hour < 0 || hour > 23 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", hour, minute)
}
