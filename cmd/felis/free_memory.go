package main

import (
	"context"

	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// clusterFreeMemory reports what each online, schedulable node can still promise a new server.
func clusterFreeMemory(cs kubernetes.Interface) func(context.Context) ([]nodecontrol.NodeMemory, error) {
	return func(ctx context.Context) ([]nodecontrol.NodeMemory, error) {
		nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		pods, err := cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		return unrequestedMemory(nodes.Items, pods.Items), nil
	}
}

// maintenanceReserve keeps room on each node for the Jobs Felis runs beside its servers: a backup or file operation, a disk scan and a file browser.
const maintenanceReserve = 256 << 20

// unrequestedMemory is each schedulable node's allocatable memory less what its live pods request and the maintenance reserve.
func unrequestedMemory(nodes []corev1.Node, pods []corev1.Pod) []nodecontrol.NodeMemory {
	requested := map[string]int64{}
	for i := range pods {
		p := &pods[i]
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		requested[p.Spec.NodeName] += podMemoryRequest(p)
	}
	out := []nodecontrol.NodeMemory{}
	for i := range nodes {
		n := &nodes[i]
		if n.Spec.Unschedulable || !placement.Online(n) {
			continue
		}
		out = append(out, nodecontrol.NodeMemory{
			Node:     n.Name,
			Bytes:    max(n.Status.Allocatable.Memory().Value()-requested[n.Name]-maintenanceReserve, 0),
			Capacity: n.Status.Capacity.Memory().Value(),
		})
	}
	return out
}

// podMemoryRequest is the larger of the containers' summed requests and any single init container's, plus the pod overhead.
func podMemoryRequest(p *corev1.Pod) int64 {
	var sum int64
	for _, c := range p.Spec.Containers {
		sum += c.Resources.Requests.Memory().Value()
	}
	for _, c := range p.Spec.InitContainers {
		sum = max(sum, c.Resources.Requests.Memory().Value())
	}
	return sum + p.Spec.Overhead.Memory().Value()
}
