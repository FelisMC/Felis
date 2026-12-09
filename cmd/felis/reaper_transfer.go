package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const hostnameLabel = "kubernetes.io/hostname"

// reaperTransfer returns the archive-service uploader the reaper archives through, or nil when it reads worlds from a mounted root.
func reaperTransfer(cl client.Client, cfg *config.Config) (*distributed.Manager, error) {
	image := os.Getenv("FELIS_IMAGE")
	if os.Getenv("FELIS_DISTRIBUTED") == "true" {
		return distributionManager(cl, cfg, image)
	}
	url := os.Getenv("FELIS_ARCHIVE_URL")
	if url == "" {
		return nil, nil
	}
	key := os.Getenv(archivetransfer.KeyEnv)
	if len(key) < 32 || image == "" || cfg.Archive.Store != "tarLocal" {
		return nil, errors.New("felis reaper: the archive service needs its key, the Felis image and tarLocal")
	}
	return &distributed.Manager{
		Client:    cl,
		Namespace: cfg.K8s.Namespace,
		Image:     image,
		Archive:   archivetransfer.Client{URL: url, Root: cfg.Archive.LocalPath, Key: key},
		Resolve:   volumeWorld(cl, cfg.K8s.Namespace),
	}, nil
}

// volumeWorld leaves the upload Job to the scheduler, which follows the world volume, and refuses a volume whose nodes are all offline.
func volumeWorld(cl client.Reader, namespace string) placement.Resolver {
	return func(ctx context.Context, name string) (placement.World, error) {
		var s v1alpha1.MinecraftServer
		if err := cl.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &s); err != nil {
			return placement.World{}, err
		}
		world := placement.World{Claim: s.WorldPVC()}
		hosts, err := volumeHosts(ctx, cl, namespace, world.Claim)
		if err != nil || len(hosts) == 0 {
			return world, err
		}
		for _, host := range hosts {
			var nodes corev1.NodeList
			if err := cl.List(ctx, &nodes, client.MatchingLabels{hostnameLabel: host}); err != nil {
				return world, err
			}
			for i := range nodes.Items {
				if placement.Online(&nodes.Items[i]) {
					return world, nil
				}
			}
		}
		return world, fmt.Errorf("the node holding %s (%v) is offline", world.Claim, hosts)
	}
}

// volumeHosts names the hosts a node-local volume is bound to; network volumes name none.
func volumeHosts(ctx context.Context, cl client.Reader, namespace, claim string) ([]string, error) {
	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(ctx, client.ObjectKey{Namespace: namespace, Name: claim}, &pvc); err != nil {
		return nil, err
	}
	if pvc.Spec.VolumeName == "" {
		return nil, nil
	}
	var pv corev1.PersistentVolume
	if err := cl.Get(ctx, client.ObjectKey{Name: pvc.Spec.VolumeName}, &pv); err != nil {
		return nil, err
	}
	if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
		return nil, nil
	}
	var hosts []string
	for _, term := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
		for _, e := range term.MatchExpressions {
			if e.Key == hostnameLabel && e.Operator == corev1.NodeSelectorOpIn {
				hosts = append(hosts, e.Values...)
			}
		}
	}
	return hosts, nil
}
