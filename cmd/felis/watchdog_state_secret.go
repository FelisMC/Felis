package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"felis.lolicon.best/internal/platform"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// watchdogStateKey holds the state file in the Secret.
const watchdogStateKey = "state.json"

// pullWatchdogState copies the state kept in the Secret to path; an empty Secret leaves no file.
func pullWatchdogState(name, path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cl, err := buildSystemServerClient()
	if err != nil {
		return fmt.Errorf("reach the cluster for the %s Secret: %w", name, err)
	}
	var s corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.ControlNamespace(), Name: name}, &s); err != nil {
		return fmt.Errorf("read Secret %s: %w", name, err)
	}
	if len(s.Data[watchdogStateKey]) == 0 {
		return nil
	}
	return os.WriteFile(path, s.Data[watchdogStateKey], 0o600)
}

func pushWatchdogState(name, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cl, err := buildSystemServerClient()
	if err != nil {
		return fmt.Errorf("reach the cluster for the %s Secret: %w", name, err)
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var s corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.ControlNamespace(), Name: name}, &s); err != nil {
			return err
		}
		if s.Data == nil {
			s.Data = map[string][]byte{}
		}
		s.Data[watchdogStateKey] = raw
		return cl.Update(ctx, &s)
	})
}
