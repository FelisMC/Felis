package api

import (
	"context"

	corev1 "k8s.io/api/core/v1"
)

type sizeDrift struct{ cached, actual ResourceSpec }

// SizeSweep corrects the cached size of a server whose resize ended between the database and the cluster write.
type SizeSweep struct {
	Cluster interface {
		ListServers(ctx context.Context) ([]ServerInfo, error)
	}
	Repo  *PGRepo
	drift map[string]sizeDrift
}

// Run corrects only a difference that the previous run saw too, because a running resize differs for a moment.
func (s *SizeSweep) Run(ctx context.Context) error {
	cached, err := s.Repo.ServerResources(ctx)
	if err != nil {
		return err
	}
	servers, err := s.Cluster.ListServers(ctx)
	if err != nil {
		return err
	}
	previous := s.drift
	s.drift = map[string]sizeDrift{}
	for i := range servers {
		name := servers[i].Name
		size, live := cached[name]
		found := sizeDrift{cached: size, actual: resourcesOf(&servers[i])}
		if !live || found.cached == found.actual {
			continue
		}
		if previous[name] != found {
			s.drift[name] = found
			continue
		}
		if err := s.Repo.correctServerResources(ctx, name, found); err != nil {
			return err
		}
	}
	return nil
}

func resourcesOf(info *ServerInfo) ResourceSpec {
	return ResourceSpec{
		CPUMilli:  quantityToMilli(info.Resources.Limits[corev1.ResourceCPU]),
		MemoryMB:  quantityToMB(info.Resources.Limits[corev1.ResourceMemory]),
		StorageMB: worldStorageMB(info.StorageSize),
	}
}
