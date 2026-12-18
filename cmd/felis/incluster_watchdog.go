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

// The watchdog ConfigMap carries the watchdog's open alerts to the panel and the owner's quiet window and ignore list back.
const (
	watchdogAlertsKey  = "alerts.json"
	watchdogIgnoredKey = "ignored.json"
	watchdogQuietKey   = "quiet-until"
)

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

func publishWatchdogAlerts(ctx context.Context, cl client.Client, ns, name string, alerts map[string]*watchdog.Alert) error {
	raw, err := json.Marshal(alerts)
	if err != nil {
		return err
	}
	return updateWatchdogConfigMap(ctx, cl, ns, name, func(data map[string]string) error {
		data[watchdogAlertsKey] = string(raw)
		return nil
	})
}

// clusterWatchdog is what the panel reads from and writes to the watchdog ConfigMap.
type clusterWatchdog struct {
	cl       client.Client
	ns, name string
}

func (w clusterWatchdog) view(ctx context.Context, now time.Time) (alerts []hostAlert, ignored []string, quiet *time.Time, problem string) {
	alerts, ignored = []hostAlert{}, []string{}
	var cm corev1.ConfigMap
	if err := w.cl.Get(ctx, client.ObjectKey{Namespace: w.ns, Name: w.name}, &cm); err != nil {
		if apierrors.IsNotFound(err) {
			return alerts, ignored, nil, ""
		}
		return alerts, ignored, nil, err.Error()
	}
	set, err := watchdog.ParseIgnored([]byte(cm.Data[watchdogIgnoredKey]))
	if err != nil {
		problem = fmt.Sprintf("the ignore list: %v", err)
	}
	open := map[string]*watchdog.Alert{}
	if raw := cm.Data[watchdogAlertsKey]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &open); err != nil {
			problem = fmt.Sprintf("the watchdog's alerts: %v", err)
		}
	}
	alerts, ignored = hostAlertsFrom(open, set)
	if until := watchdog.ParseQuiet(cm.Data[watchdogQuietKey]); until.After(now) {
		quiet = &until
	}
	return alerts, ignored, quiet, problem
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
