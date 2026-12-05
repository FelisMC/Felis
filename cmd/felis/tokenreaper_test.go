package main

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestJoinTokenIsRevokedOnceANewNodeIsReady(t *testing.T) {
	node := func(name string, ready bool) corev1.Node {
		status := corev1.ConditionFalse
		if ready {
			status = corev1.ConditionTrue
		}
		return corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}}},
		}
	}
	known := map[string]bool{"controller": true}

	rounds := [][]corev1.Node{
		{node("controller", true), node("worker-1", false)},
		{node("controller", true), node("worker-1", true)},
	}
	lists := 0
	waitForNewReadyNode(context.Background(), func(context.Context) ([]corev1.Node, error) {
		r := rounds[min(lists, len(rounds)-1)]
		lists++
		return r, nil
	}, known, time.Millisecond)
	if lists != 2 {
		t.Errorf("revoked after %d node lists, want 2: when worker-1 turned Ready", lists)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	waitForNewReadyNode(ctx, func(context.Context) ([]corev1.Node, error) {
		return []corev1.Node{node("controller", true)}, nil
	}, known, time.Millisecond)
	if ctx.Err() == nil {
		t.Error("revoked before the token expired although no new node joined")
	}
}
