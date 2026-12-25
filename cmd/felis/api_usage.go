package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"felis.lolicon.best/internal/api"
)

// recordPlayed keeps the world of a server with players on it counted as played until the last one leaves.
func recordPlayed(ctx context.Context, cluster *api.K8sCluster, repo *api.PGRepo) error {
	servers, err := cluster.ListServers(ctx)
	if err != nil {
		return err
	}
	var played []string
	for _, s := range servers {
		if s.PlayersOnline > 0 {
			played = append(played, s.Name)
		}
	}
	if len(played) == 0 {
		return nil
	}
	return repo.RecordActivity(ctx, played)
}

func sampleUsage(ctx context.Context, a *api.API, stderr io.Writer) {
	ticker := time.NewTicker(api.UsageInterval)
	defer ticker.Stop()
	for {
		sample, cancel := context.WithTimeout(ctx, 10*time.Second)
		servers, err := a.Cluster.ListServers(sample)
		if err == nil {
			err = a.Usage.Collect(sample, servers, time.Now())
		}
		cancel()
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(stderr, "felis api: resource sampling: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
