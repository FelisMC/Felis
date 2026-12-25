package platform

import (
	"os"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

const (
	LabelName      = "app.kubernetes.io/name"
	LabelComponent = "app.kubernetes.io/component"
	LabelPartOf    = "app.kubernetes.io/part-of"

	appName            = "felis"
	controlPlanePartOf = "felis-control-plane"

	ComponentAPI      = "api"
	ComponentVelocity = "velocity"

	// ComponentPostgres must stay outside part-of=felis-control-plane so RCON and internal-API peers cannot select it.
	ComponentPostgres = "postgres"

	// ComponentCloudflared must stay outside part-of=felis-control-plane so it cannot reach Postgres, Registry, RCON or game Pods.
	ComponentCloudflared = "cloudflared"
)

const (
	SAAPI      = "felis-api"
	SAOperator = "felis-operator"
	SAReaper   = "felis-reaper"
)

// Leader leases prevent old and replacement controller Pods from acting concurrently after node loss.
const (
	LeaseAPILoops = "felis-api-loops"
	LeaseOperator = "felis-operator"
)

const (
	DefaultControlNamespace   = "felis"
	DefaultMinecraftNamespace = "minecraft"
	DefaultBuildNamespace     = "felis-build"
	DefaultPanelNodePort      = int32(30443)

	VelocityName = "felis-velocity"

	// DefaultCloudflaredImage is pinned by multi-arch manifest digest.
	DefaultCloudflaredImage = "docker.io/cloudflare/cloudflared:2026.12.2@sha256:1984c699f48667554b8249e4f4953bf3d217ec20a9f6974a3770fb79712087e4"
	CloudflaredName         = "felis-cloudflared"
	CloudflaredSecretName   = "felis-cloudflared"
	CloudflaredTokenKey     = "tunnel-token"
)

type Object interface {
	runtime.Object
	metav1.Object
}

type Params struct {
	ControllerHA     bool
	ControlNamespace string
	// MinecraftNamespace and BuildNamespace hold the callers felis-api's internal port admits.
	MinecraftNamespace string
	BuildNamespace     string
}

const serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// ControlNamespace is where the control plane runs: FELIS_NAMESPACE on a host, the pod's own namespace inside the control plane.
func ControlNamespace() string {
	if ns := os.Getenv("FELIS_NAMESPACE"); ns != "" {
		return ns
	}
	raw, err := os.ReadFile(serviceAccountNamespaceFile)
	if ns := strings.TrimSpace(string(raw)); err == nil && ns != "" {
		return ns
	}
	return DefaultControlNamespace
}

func (p Params) withDefaults() Params {
	if p.ControlNamespace == "" {
		p.ControlNamespace = DefaultControlNamespace
	}
	if p.MinecraftNamespace == "" {
		p.MinecraftNamespace = DefaultMinecraftNamespace
	}
	if p.BuildNamespace == "" {
		p.BuildNamespace = DefaultBuildNamespace
	}
	return p
}
