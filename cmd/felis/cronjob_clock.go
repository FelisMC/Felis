package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/watchdog"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// releaseCronJobs lets the platform's CronJobs run again whose last run is dated ahead of the clock; Kubernetes would wait for that date.
func releaseCronJobs(ctx context.Context, cl client.Client, namespaces []string, stderr io.Writer) error {
	now, err := watchdog.ControllersNow(ctx, cl, time.Now())
	if err != nil {
		return err
	}
	var errs []error
	for _, ns := range namespaces {
		var list batchv1.CronJobList
		if err := cl.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{platform.LabelName: "felis"}); err != nil {
			errs = append(errs, fmt.Errorf("list cronjobs in %s: %w", ns, err))
			continue
		}
		for i := range list.Items {
			if err := releaseCronJob(ctx, cl, &list.Items[i], now, stderr); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", list.Items[i].Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

func releaseCronJob(ctx context.Context, cl client.Client, cj *batchv1.CronJob, now time.Time, stderr io.Writer) error {
	until, waits := watchdog.CronJobDatedAhead(cj, now)
	succeededAhead := datedAhead(cj.Status.LastSuccessfulTime, now)
	if !waits && !succeededAhead {
		return nil
	}
	// Kubernetes would take the last success from these runs again, and keep them in place of newer ones.
	runsErr := deleteRunsAhead(ctx, cl, cj, now)
	patch := client.MergeFrom(cj.DeepCopy())
	if succeededAhead {
		cj.Status.LastSuccessfulTime = nil
	}
	if waits {
		cj.Status.LastScheduleTime = nil
	}
	if waits && watchdog.DatedAhead(cj.CreationTimestamp.Time, now) {
		cj.Status.LastScheduleTime = &metav1.Time{Time: now}
	}
	if err := cl.Status().Patch(ctx, cj, patch); err != nil {
		return errors.Join(runsErr, fmt.Errorf("reset the last run: %w", err))
	}
	if waits {
		fmt.Fprintf(stderr, "felis api: CronJob %s waited for %s, which is ahead of the clock; it runs on its schedule again\n", cj.Name, until.UTC().Format(time.RFC3339))
	}
	return runsErr
}

func deleteRunsAhead(ctx context.Context, cl client.Client, cj *batchv1.CronJob, now time.Time) error {
	var jobs batchv1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace(cj.Namespace)); err != nil {
		return fmt.Errorf("list jobs: %w", err)
	}
	var errs []error
	for i := range jobs.Items {
		j := &jobs.Items[i]
		ahead := datedAhead(&j.CreationTimestamp, now) || datedAhead(j.Status.CompletionTime, now)
		if !ahead || !metav1.IsControlledBy(j, cj) || !maintenance.JobFinished(j) {
			continue
		}
		err := cl.Delete(ctx, j, client.PropagationPolicy(metav1.DeletePropagationBackground))
		if client.IgnoreNotFound(err) != nil {
			errs = append(errs, fmt.Errorf("delete job %s: %w", j.Name, err))
		}
	}
	return errors.Join(errs...)
}

func datedAhead(t *metav1.Time, now time.Time) bool {
	return t != nil && watchdog.DatedAhead(t.Time, now)
}
