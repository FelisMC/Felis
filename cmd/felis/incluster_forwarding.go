package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// setForwarding switches a user server between modern and legacy (BungeeCord) forwarding.
func (c *inClusterNodeControl) setForwarding(ctx context.Context, server string, legacy bool, out io.Writer) error {
	var ms v1alpha1.MinecraftServer
	if err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.worldNamespace(), Name: server}, &ms); err != nil {
		return fmt.Errorf("server %s: %w", server, err)
	}
	if ms.Labels[v1alpha1.LabelSystemRole] != "" {
		return errors.New("the login space and the lobby keep modern forwarding")
	}
	patch := client.MergeFrom(ms.DeepCopy())
	done := "%s is back on modern forwarding"
	if legacy {
		metav1.SetMetaDataLabel(&ms.ObjectMeta, v1alpha1.LabelForwarding, v1alpha1.ForwardingLegacy)
		done = "%s now receives the player's identity BungeeCord-style; the proxy applies it at its next server-list refresh"
	} else {
		delete(ms.Labels, v1alpha1.LabelForwarding)
	}
	// A process keeps its launch settings until a restart, so the switch asks for one; the operator holds it back while the server is frozen.
	running := ms.Spec.DesiredState == v1alpha1.DesiredRunning && ms.Status.Phase == v1alpha1.PhaseRunning
	frozen := ms.Status.Hibernation != nil
	if (running || frozen) && ms.Annotations[v1alpha1.AnnotationRestart] == "" {
		metav1.SetMetaDataAnnotation(&ms.ObjectMeta, v1alpha1.AnnotationRestart, time.Now().UTC().Format(time.RFC3339Nano))
		done += "; the server restarts to apply it"
		if frozen {
			done += " as soon as it wakes from hibernation"
		}
	}
	if err := c.cl.Patch(ctx, &ms, patch); err != nil {
		return fmt.Errorf("server %s: %w", server, err)
	}
	fmt.Fprintf(out, done+"\n", server)
	return nil
}
