package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/watchdog"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The watchdog ConfigMap carries the watchdog's open alerts and host figures to the panel and the owner's quiet window and ignore list back.
const (
	watchdogAlertsKey  = "alerts.json"
	watchdogHostKey    = "host.json"
	watchdogIgnoredKey = "ignored.json"
	watchdogQuietKey   = "quiet-until"
)

// hostFiguresMaxAge leaves room for an hourly watchdog schedule.
const hostFiguresMaxAge = 2 * time.Hour

func updateWatchdogConfigMap(ctx context.Context, cl client.Client, ns, name string, change func(data map[string]string) error) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cm corev1.ConfigMap
		err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &cm)
		if apierrors.IsNotFound(err) {
			cm = corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: map[string]string{platform.LabelName: "felis"}},
				Data:       map[string]string{},
			}
			if err := change(cm.Data); err != nil {
				return err
			}
			err = cl.Create(ctx, &cm)
			if apierrors.IsAlreadyExists(err) {
				return apierrors.NewConflict(corev1.Resource("configmaps"), name, err)
			}
			return err
		}
		if err != nil {
			return err
		}
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		if err := change(cm.Data); err != nil {
			return err
		}
		return cl.Update(ctx, &cm)
	})
}

func publishWatchdogRun(ctx context.Context, cl client.Client, ns, name string, alerts map[string]*watchdog.Alert, host watchdog.HostUsage) error {
	rawAlerts, err := json.Marshal(alerts)
	if err != nil {
		return err
	}
	rawHost, err := json.Marshal(host)
	if err != nil {
		return err
	}
	return updateWatchdogConfigMap(ctx, cl, ns, name, func(data map[string]string) error {
		data[watchdogAlertsKey] = string(rawAlerts)
		data[watchdogHostKey] = string(rawHost)
		return nil
	})
}

// clusterWatchdog is what the panel reads from and writes to the watchdog ConfigMap.
type clusterWatchdog struct {
	cl       client.Client
	ns, name string
}

// describe fills the alerts and host figures of the overview, leaving out figures older than hostFiguresMaxAge.
func (w clusterWatchdog) describe(ctx context.Context, ov *hostOverview) {
	var cm corev1.ConfigMap
	err := w.cl.Get(ctx, client.ObjectKey{Namespace: w.ns, Name: w.name}, &cm)
	if apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		ov.AlertsError = err.Error()
		return
	}
	set, err := watchdog.ParseIgnored([]byte(cm.Data[watchdogIgnoredKey]))
	if err != nil {
		ov.AlertsError = fmt.Sprintf("the ignore list: %v", err)
	}
	open := map[string]*watchdog.Alert{}
	if raw := cm.Data[watchdogAlertsKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &open); err != nil {
			ov.AlertsError = fmt.Sprintf("the watchdog's alerts: %v", err)
		}
	}
	ov.Alerts, ov.Ignored = hostAlertsFrom(open, set)
	if until := watchdog.ParseQuiet(cm.Data[watchdogQuietKey]); until.After(ov.At) {
		ov.QuietUntil = &until
	}
	var usage watchdog.HostUsage
	if json.Unmarshal([]byte(cm.Data[watchdogHostKey]), &usage) != nil || ov.At.Sub(usage.At) > hostFiguresMaxAge {
		return
	}
	ov.MeasuredAt = &usage.At
	for _, d := range usage.Disks {
		ov.Disks = append(ov.Disks, hostDisk{Path: d.Path, Total: d.Total, Available: d.Available})
	}
	if usage.Memory != nil {
		ov.Memory = new(hostMemory(*usage.Memory))
	}
}

func (w clusterWatchdog) setQuiet(ctx context.Context, until time.Time) error {
	return updateWatchdogConfigMap(ctx, w.cl, w.ns, w.name, func(data map[string]string) error {
		if until.IsZero() {
			delete(data, watchdogQuietKey)
		} else {
			data[watchdogQuietKey] = strconv.FormatInt(until.Unix(), 10)
		}
		return nil
	})
}

func (w clusterWatchdog) setIgnored(ctx context.Context, key string, ignored bool) error {
	return updateWatchdogConfigMap(ctx, w.cl, w.ns, w.name, func(data map[string]string) error {
		set, err := watchdog.ParseIgnored([]byte(data[watchdogIgnoredKey]))
		if err != nil {
			return errors.Join(errors.New("the ignore list does not read"), err)
		}
		if ignored {
			set[key] = true
		} else {
			delete(set, key)
		}
		data[watchdogIgnoredKey] = string(watchdog.IgnoredList(set))
		return nil
	})
}
