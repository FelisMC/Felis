package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestOffsiteWriterIDOutlivesThePod(t *testing.T) {
	_, cl := newDBTestRig(t)
	ctx := context.Background()
	key := client.ObjectKey{Namespace: platform.DefaultControlNamespace, Name: offsiteStatusConfigMap}
	const id = "0123456789abcdef"
	synced := time.Date(2026, 12, 1, 3, 17, 0, 0, time.UTC)

	path, finish, err := pullOffsiteStatus(ctx, cl, key, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), offsite.HostIDFile), []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := offsite.WriteStatus(path, offsite.Status{LastSuccess: synced}); err != nil {
		t.Fatal(err)
	}
	if err := finish(true); err != nil {
		t.Fatal(err)
	}

	next, finish, err := pullOffsiteStatus(ctx, cl, key, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer finish(false)
	if got, err := offsite.HostLease(next).ID(); err != nil || got != id {
		t.Fatalf("the next pod's writer id = %q, %v; want %q, or the install would stand by on its own bucket", got, err, id)
	}
	if st, err := readOffsiteStatusConfigMap(ctx, cl, key); err != nil || st == nil || !st.LastSuccess.Equal(synced) {
		t.Fatalf("the panel reads the record as %+v, %v", st, err)
	}
}

func TestInClusterOffsiteKeepsTheKeyItsCopiesAreSealedWith(t *testing.T) {
	sealing, err := offsite.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	other, err := offsite.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := offsite.ParseKey(sealing)
	record, _ := json.Marshal(offsite.Status{LastSuccess: time.Now().UTC(), KeyID: offsite.KeyID(raw)})
	ns := platform.DefaultControlNamespace
	nc, cl := newDBTestRig(t,
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.ConfigSecretName}, Data: map[string][]byte{"felis.toml": nil}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: offsiteSecret}, Data: map[string][]byte{
			offsiteAccessKeyKey: []byte("access"), offsiteSecretKeyKey: []byte("secret"), offsiteKeyKey: []byte(sealing),
		}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: offsiteStatusConfigMap}, Data: map[string]string{"status.json": string(record)}},
	)
	ctx := context.Background()
	req := nodecontrol.Request{
		Action:  "offsite-configure",
		Params:  map[string]string{"endpoint": "https://s3.example", "bucket": "felis"},
		Secrets: map[string]string{"key": other},
	}

	err = nc.configureOffsite(ctx, restoreTaskID, req, func(string) {}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "sealed") {
		t.Fatalf("configure with another key = %v, want a refusal", err)
	}
	var kept corev1.Secret
	if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: offsiteSecret}, &kept); err != nil {
		t.Fatal(err)
	}
	if string(kept.Data[offsiteKeyKey]) != sealing {
		t.Fatal("the refused key replaced the one the bucket's copies are sealed with")
	}
}
