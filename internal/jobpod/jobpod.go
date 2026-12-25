// Package jobpod builds the pod settings shared by the game servers and the build, backup, restore, export and file Jobs.
package jobpod

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func Limits(cpu, mem string) (corev1.ResourceList, error) {
	cpuQty, err := resource.ParseQuantity(cpu)
	if err != nil {
		return nil, fmt.Errorf("invalid cpu limit %q: %w", cpu, err)
	}
	memQty, err := resource.ParseQuantity(mem)
	if err != nil {
		return nil, fmt.Errorf("invalid memory limit %q: %w", mem, err)
	}
	return corev1.ResourceList{corev1.ResourceCPU: cpuQty, corev1.ResourceMemory: memQty}, nil
}

// Requests reserves cpu and mem, capped by limits, because requesting the full limit would leave a small node unable to schedule the Job.
func Requests(limits corev1.ResourceList, cpu, mem string) corev1.ResourceList {
	requests := corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(mem)}
	for name, limit := range limits {
		if limit.Cmp(requests[name]) < 0 {
			requests[name] = limit
		}
	}
	return requests
}

// Literal keeps Kubernetes from expanding $(NAME) and $$ in a container argument or environment value.
func Literal(value string) string {
	return strings.ReplaceAll(value, "$", "$$")
}

func LiteralArgs(args []string) []string {
	literal := make([]string, len(args))
	for i, arg := range args {
		literal[i] = Literal(arg)
	}
	return literal
}

// SecurityContext permits root, which reads private game files, and omits a zero fsGroup because setting one re-owns the whole volume.
func SecurityContext(uid, gid, fsGroup int64) *corev1.PodSecurityContext {
	sc := &corev1.PodSecurityContext{
		RunAsNonRoot: new(false),
		RunAsUser:    new(uid),
		RunAsGroup:   new(gid),
	}
	if fsGroup > 0 {
		sc.FSGroup = new(fsGroup)
	}
	return sc
}
