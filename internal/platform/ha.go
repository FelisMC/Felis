package platform

import (
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const haEvictionSeconds int64 = 30

func haTolerations(p Params) []corev1.Toleration {
	if !p.ControllerHA {
		return nil
	}
	seconds := haEvictionSeconds
	var out []corev1.Toleration
	for _, key := range []string{corev1.TaintNodeUnreachable, corev1.TaintNodeNotReady} {
		out = append(out, corev1.Toleration{Key: key, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute, TolerationSeconds: &seconds})
	}
	return out
}

func withPostgres(p Params) *corev1.Affinity {
	if !p.ControllerHA {
		return nil
	}
	return &corev1.Affinity{PodAffinity: &corev1.PodAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
			LabelSelector: &metav1.LabelSelector{MatchLabels: postgresLabels()},
			Namespaces:    []string{p.ControlNamespace},
			TopologyKey:   "kubernetes.io/hostname",
		}},
	}}
}

// controlPlanePlacement matches the chart's felis.placement, which also starts pods on a full disk.
func controlPlanePlacement(p Params, spec *corev1.PodSpec) {
	spec.Tolerations = append(spec.Tolerations, corev1.Toleration{Key: corev1.TaintNodeDiskPressure, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule})
	spec.Tolerations = append(spec.Tolerations, haTolerations(p)...)
	if a := withPostgres(p); a != nil {
		spec.Affinity = a
	}
}

func controllerRoleSelector() map[string]string {
	return map[string]string{placement.LabelRole: placement.RoleController}
}

func ControllerPlacement(controllerNode string, distributed, ha bool) (map[string]string, []corev1.Toleration) {
	if ha {
		return controllerRoleSelector(), haTolerations(Params{ControllerHA: true})
	}
	if controllerNode != "" {
		return map[string]string{placement.LabelIdentity: controllerNode, placement.LabelRole: placement.RoleController}, nil
	}
	if distributed {
		return controllerRoleSelector(), nil
	}
	return nil, nil
}
