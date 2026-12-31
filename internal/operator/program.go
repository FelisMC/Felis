package operator

import (
	"strconv"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/jobpod"
	corev1 "k8s.io/api/core/v1"
)

const (
	// programGraceSeconds is shorter than a game server's, because a program has no world to save.
	programGraceSeconds int64 = 30
	// programGateProbe is a port only the policies close; a program may reach the Kubernetes API, which proves nothing about them.
	programGateProbe = "kube-dns.kube-system.svc:9153"
)

// applyProgram turns the Pod of a game server into that of a program, which runs any command as any user and has no probes.
func applyProgram(pod *corev1.PodSpec, server *v1alpha1.MinecraftServer, o podOptions) error {
	program := server.Spec.Program
	if err := v1alpha1.ValidateProgram(program); err != nil {
		return err
	}
	uid, gid, err := program.User()
	if err != nil {
		return err
	}
	c := &pod.Containers[0]
	c.ReadinessProbe, c.StartupProbe, c.LivenessProbe, c.Ports = nil, nil, nil, nil
	if program.CommandLine != "" {
		c.WorkingDir = dataMountPath
		c.Command, c.Args = jobpod.LiteralArgs([]string{"/bin/sh", "-c", program.CommandLine}), nil
		// As process 1, a program without a signal handler of its own would ignore the signal to end.
		pod.ShareProcessNamespace = new(true)
	}
	// Root keeps the owners its files have; any other user gets them all.
	prepare := []string{"--keep-owners"}
	if uid != 0 {
		prepare = []string{"--uid", strconv.FormatInt(uid, 10), "--gid", strconv.FormatInt(gid, 10)}
	}
	for _, m := range program.Mounts {
		c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: dataVolumeName, MountPath: m.Path, SubPath: m.Source})
		prepare = append(prepare, "--folder", jobpod.Literal(m.Source))
	}
	c.SecurityContext = programSecurityContext(uid, gid)
	// A group on the volume opens its files to that group, which databases refuse.
	pod.SecurityContext.FSGroup, pod.SecurityContext.FSGroupChangePolicy = nil, nil
	pod.InitContainers = []corev1.Container{
		prepareDataInitContainer(o.FelisImage, prepare...),
		egressGateInitContainer(o.FelisImage, programGateProbe, "--kubernetes=false"),
	}
	return nil
}

// programSecurityContext drops raw sockets, with which a Pod could pass for another one, and keeps the runtime's other capabilities.
func programSecurityContext(uid, gid int64) *corev1.SecurityContext {
	return &corev1.SecurityContext{
		RunAsUser:    new(uid),
		RunAsGroup:   new(gid),
		RunAsNonRoot: new(false),
		Privileged:   new(false),
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"NET_RAW"}},
	}
}
