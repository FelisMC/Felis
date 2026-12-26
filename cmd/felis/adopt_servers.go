package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/naming"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const adoptServersRetry = time.Minute

// keepServersRecorded runs adoptServers when this replica takes the lease and retries until one pass succeeds.
func keepServersRecorded(ctx context.Context, cl client.Client, db *sql.DB, ns string, stderr io.Writer) {
	for {
		err := adoptServers(ctx, cl, db, ns, stderr)
		if err == nil {
			return
		}
		fmt.Fprintf(stderr, "felis api: servers missing from the database: %v; retrying in %s\n", err, adoptServersRetry)
		select {
		case <-ctx.Done():
			return
		case <-time.After(adoptServersRetry):
		}
	}
}

// adoptServers records servers of the cluster that a restored database does not know, so that they can be managed and assigned.
func adoptServers(ctx context.Context, cl client.Client, db *sql.DB, ns string, stderr io.Writer) error {
	// A new server gets its row before its object, so the objects are read first.
	var servers v1alpha1.MinecraftServerList
	if err := cl.List(ctx, &servers, client.InNamespace(ns)); err != nil {
		return fmt.Errorf("list the servers: %w", err)
	}
	recorded, err := dbbackup.LiveServers(ctx, db)
	if err != nil {
		return fmt.Errorf("read the recorded servers: %w", err)
	}
	var errs []error
	for i := range servers.Items {
		if recorded[servers.Items[i].Name] {
			continue
		}
		if err := adoptServer(ctx, cl, db, &servers.Items[i], stderr); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", servers.Items[i].Name, err))
		}
	}
	return errors.Join(errs...)
}

func adoptServer(ctx context.Context, cl client.Client, db *sql.DB, ms *v1alpha1.MinecraftServer, stderr io.Writer) error {
	if naming.IsSystemServer(ms.Name) || ms.Labels[v1alpha1.LabelSystemRole] != "" {
		return nil
	}
	// A server deleted since the list has lost its row for good.
	err := cl.Get(ctx, client.ObjectKeyFromObject(ms), ms)
	if apierrors.IsNotFound(err) || (err == nil && !ms.DeletionTimestamp.IsZero()) {
		return nil
	}
	if err != nil {
		return err
	}
	adopted, err := dbbackup.AdoptServer(ctx, db, ms.Name, ms.Spec.Subdomain, ms.CreationTimestamp.Time)
	if err != nil || !adopted {
		return err
	}
	fmt.Fprintf(stderr, "felis api: server %s was missing from the database and is recorded again, protected and without an owner\n", ms.Name)
	return nil
}
