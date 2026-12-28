package api

import (
	"fmt"
	"slices"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type StartupStatus struct {
	Stage         string `json:"stage"`
	Container     string `json:"container,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Message       string `json:"message,omitempty"`
	StartedAt     string `json:"startedAt,omitempty"`
	LogsAvailable bool   `json:"logsAvailable"`
}

func latestActivePod(pods []corev1.Pod) *corev1.Pod {
	var latest *corev1.Pod
	for i := range pods {
		if pods[i].DeletionTimestamp == nil && (latest == nil || pods[i].CreationTimestamp.After(latest.CreationTimestamp.Time)) {
			latest = &pods[i]
		}
	}
	return latest
}

func failedExit(s *StartupStatus, container string, t *corev1.ContainerStateTerminated) {
	s.Stage, s.Container, s.Reason, s.Message = "failed", container, t.Reason, strings.TrimSpace(t.Message)
	if s.Message == "" {
		s.Message = fmt.Sprintf("Container %s exited with code %d", container, t.ExitCode)
	}
}

func applyContainerStartupStatus(s *StartupStatus, c corev1.ContainerStatus) {
	if w := c.State.Waiting; w != nil {
		switch w.Reason {
		case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "InvalidImageName",
			"CreateContainerConfigError", "CreateContainerError", "RunContainerError":
			s.Stage, s.Reason, s.Message = "failed", w.Reason, w.Message
			// During back-off the previous exit explains the failure.
			if last := c.LastTerminationState.Terminated; w.Reason == "CrashLoopBackOff" && last != nil {
				failedExit(s, c.Name, last)
			}
		default:
			if s.Stage != "failed" {
				s.Reason, s.Message = w.Reason, w.Message
			}
		}
	}
	if t := c.State.Terminated; t != nil && (t.ExitCode != 0 || c.Name == serverLogContainer) {
		failedExit(s, c.Name, t)
	}
	if c.State.Running == nil || s.Stage == "failed" {
		return
	}
	switch c.Name {
	case installContainer:
		s.Stage = "installing"
	case serverLogContainer:
		s.Stage = "booting"
	}
}

func startupStatus(ms *v1alpha1.MinecraftServer, pods []corev1.Pod) *StartupStatus {
	s := &StartupStatus{Stage: "creating"}
	if ms.Status.Phase == v1alpha1.PhaseFailed {
		s.Stage = "failed"
	}
	if ms.Status.StartRequestedAt != nil {
		s.StartedAt = ms.Status.StartRequestedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	if c := meta.FindStatusCondition(ms.Status.Conditions, v1alpha1.ConditionReady); c != nil {
		s.Reason, s.Message = c.Reason, c.Message
		// The pod of a lost node reports only symptoms.
		if c.Status == metav1.ConditionFalse && c.Reason == "NodeUnavailable" {
			s.Stage = "failed"
			return s
		}
	}
	p := latestActivePod(pods)
	if p == nil {
		if ms.Status.Phase == v1alpha1.PhaseRunning {
			s.Stage, s.Reason, s.Message = "failed", "GamePodMissing", "game Pod is missing; recorded Running status is no longer confirmed"
		}
		return s
	}
	s.Stage = "preparing"
	if p.Status.Phase == corev1.PodFailed {
		s.Stage, s.Reason, s.Message = "failed", p.Status.Reason, p.Status.Message
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady && (c.Status == corev1.ConditionUnknown || (ms.Status.Phase == v1alpha1.PhaseRunning && c.Status == corev1.ConditionFalse && p.Status.Phase == corev1.PodRunning)) {
			s.Stage, s.Reason, s.Message = "failed", c.Reason, c.Message
			return s
		}
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			s.Stage, s.Reason, s.Message = "scheduling", c.Reason, c.Message
			return s
		}
	}
	s.LogsAvailable = logContainer(p) != ""
	for _, c := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
		applyContainerStartupStatus(s, c)
	}
	return s
}
