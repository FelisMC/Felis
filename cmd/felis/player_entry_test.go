package main

import (
	"context"
	"strings"
	"testing"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestALobbyOnTheConfiguredImageFollowsTheNextUpgrade(t *testing.T) {
	const ns = "minecraft"
	scheme := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct{ name, chosen, want string }{
		{"image also set in the Helm values", "example.com/lobby:1", "example.com/lobby:2"},
		{"the same image with the digest the panel adds", "example.com/lobby:1" + digest, "example.com/lobby:2"},
		{"image set only in the panel", "example.com/other:1", "example.com/other:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			lobby := &v1alpha1.MinecraftServer{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: ns, Name: naming.SystemLobbyServer,
					Labels:      map[string]string{v1alpha1.LabelSystemRole: naming.SystemLobbyServer},
					Annotations: map[string]string{annotationShippedImage: "ghcr.io/felismc/lobby:0.1.0"},
				},
				Spec: v1alpha1.MinecraftServerSpec{Image: tc.chosen},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(lobby).Build()

			for _, configured := range []string{"example.com/lobby:1", "example.com/lobby:2"} {
				for _, o := range followSystemImages(ctx, cl, ns, systemImages{lobby: configured}) {
					if o.err != nil {
						t.Fatal(o.err)
					}
				}
			}

			var got v1alpha1.MinecraftServer
			if err := cl.Get(ctx, client.ObjectKeyFromObject(lobby), &got); err != nil {
				t.Fatal(err)
			}
			if got.Spec.Image != tc.want {
				t.Errorf("lobby runs %s after the upgrade, want %s", got.Spec.Image, tc.want)
			}
		})
	}
}
