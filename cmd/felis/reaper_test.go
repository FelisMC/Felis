package main

import (
	"context"
	"testing"
	"time"

	"felis.lolicon.best/internal/config"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestArchiveRetentionThatWouldExpireAtOnceIsRefused(t *testing.T) {
	for _, span := range []string{"-90d", "200000d", "999999d", "999999mo", "-1h"} {
		cfg := &config.Config{}
		cfg.Archive.Retention = span
		if rc, err := reaperConfig(cfg); err == nil {
			t.Errorf("retention %q was accepted as %v", span, rc.Retention)
		}
	}
}

func TestCleanupWaitsForARunningRebuild(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	job := func(name string, age time.Duration, conditions ...batchv1.JobCondition) *batchv1.Job {
		return &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Namespace: "felis", Name: name, CreationTimestamp: metav1.NewTime(now.Add(-age))},
			Status:     batchv1.JobStatus{Conditions: conditions},
		}
	}
	ended := batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}
	for _, tc := range []struct {
		name  string
		job   *batchv1.Job
		want  bool
		stuck bool
	}{
		{"running rebuild", job("felis-offsite-rebuild-3f9c", time.Hour), true, false},
		{"rebuild in its third pod of 12 hours", job("felis-offsite-rebuild-3f9c", 35*time.Hour), true, false},
		{"rebuild that never ended", job("felis-offsite-rebuild-3f9c", 72*time.Hour), false, true},
		{"finished rebuild", job("felis-offsite-rebuild-3f9c", 72*time.Hour, ended), false, false},
		{"other off-site task", job("felis-offsite-list-3f9c", 72*time.Hour), false, false},
	} {
		got, err := rebuildActive(context.Background(), fake.NewClientBuilder().WithObjects(tc.job).Build(), "felis", now)
		if got != tc.want || (err != nil) != tc.stuck {
			t.Errorf("%s: active = %t (%v), want %t and reported as stuck = %t", tc.name, got, err, tc.want, tc.stuck)
		}
	}
}
