// Package distributed extends the existing Job executors with archive transport and stopped migration.
package distributed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/randid"
	"felis.lolicon.best/internal/restore"
	"felis.lolicon.best/internal/worldexport"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const LabelTransfer = "felis.lolicon.best/archive-job"

type Backup struct {
	ID      string                  `json:"id"`
	Server  string                  `json:"server"`
	Owner   string                  `json:"owner"`
	Reason  string                  `json:"reason"`
	Protect string                  `json:"protect,omitempty"`
	TakenAt time.Time               `json:"takenAt"`
	Receipt archivetransfer.Receipt `json:"receipt"`
}

type pendingBackup struct {
	Ticket                 archivetransfer.Ticket
	Owner, Reason, Protect string
}

type Manager struct {
	Client                       client.Client
	Namespace, Image, Controller string
	Archive                      archivetransfer.Client
	Resolve                      placement.Resolver
	HA                           bool
	// Record is idempotent by transfer ID and runs on A after durable archive commit.
	Record func(context.Context, Backup) error
	// Damaged takes an archive that did not read back intact out of the restorable copies.
	Damaged func(ctx context.Context, ref string) error
}

func (m *Manager) CreateBackupJob(ctx context.Context, p backupjob.JobParams) error {
	world, err := m.Resolve(ctx, p.Server)
	if err != nil {
		return err
	}
	reason := "manual"
	if p.Scheduled {
		reason = backupjob.ReasonScheduled
	}
	if p.Replica {
		reason = backupjob.ReasonReplica
	}
	halfRestored := worldexport.HalfRestoredRefuse
	if p.RestoreRef != "" {
		reason = backupjob.ReasonPreRestore
		halfRestored = worldexport.HalfRestoredSkip
	}
	job, t, secretName, token, err := m.uploadJob(p.Server, world.Claim, world.Node, p.JobName, halfRestored)
	if err != nil {
		return err
	}
	if p.Live {
		// A running server: copy the world on its node first, then upload the copy.
		if err := backupjob.MakeLive(job, "world", "/world", m.Image); err != nil {
			return err
		}
	}
	meta := pendingBackup{Ticket: t, Owner: p.FormerOwner, Reason: reason, Protect: p.RestoreBackupID}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	job.Annotations = map[string]string{archivetransfer.Annotation: string(raw)}
	job.Labels[maintenance.LabelManagedBy] = "felis-backup"
	job.Labels[maintenance.LabelArchivePending] = "true"
	if reason == backupjob.ReasonScheduled || reason == backupjob.ReasonReplica {
		job.Labels[backupjob.LabelReason] = reason
	}
	if p.RestoreRef != "" {
		job.Labels[maintenance.LabelThenRestore] = maintenance.ThenRestorePending
		job.Annotations[maintenance.AnnotationRestoreRef] = p.RestoreRef
		job.Annotations[maintenance.AnnotationRestoreBackupID] = p.RestoreBackupID
		job.Annotations[maintenance.AnnotationRestoreSHA256] = p.RestoreSHA256
	}
	job.Spec.TTLSecondsAfterFinished = nil
	err = m.createJobWithSecret(ctx, job, secretName, worldexport.TokenSecretKey, token)
	if apierrors.IsAlreadyExists(err) {
		return backupjob.ErrAlreadyExists
	}
	return err
}

func transferTokenSecretName(ticketID string) string {
	if len(ticketID) > 16 {
		ticketID = ticketID[:16]
	}
	return "transfer-tok-" + ticketID
}

func (m *Manager) createJobWithSecret(ctx context.Context, job *batchv1.Job, secretName, key, token string) error {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: m.Namespace,
			Labels:    job.Labels,
		},
		Data: map[string][]byte{key: []byte(token)},
	}
	if err := m.Client.Create(ctx, secret); err != nil {
		return err
	}
	if err := m.Client.Create(ctx, job); err != nil {
		_ = m.Client.Delete(ctx, secret)
		return err
	}
	if job.UID != "" {
		ctrl := true
		block := true
		patch := client.MergeFrom(secret.DeepCopy())
		secret.OwnerReferences = []metav1.OwnerReference{{
			APIVersion:         "batch/v1",
			Kind:               "Job",
			Name:               job.Name,
			UID:                job.UID,
			Controller:         &ctrl,
			BlockOwnerDeletion: &block,
		}}
		if err := m.Client.Patch(ctx, secret, patch); err != nil {
			_ = m.Client.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground))
			_ = m.Client.Delete(ctx, secret)
			return err
		}
	}
	return nil
}

func (m *Manager) uploadJob(server, claim, node, name string, halfRestored worldexport.HalfRestored) (*batchv1.Job, archivetransfer.Ticket, string, string, error) {
	t, url, token, err := m.Archive.Issue(server, http.MethodPut, "", "", 2*time.Hour)
	if err != nil {
		return nil, t, "", "", err
	}
	secretName := transferTokenSecretName(t.ID)
	job, err := worldexport.ExportJob(worldexport.JobParams{Server: server, ID: t.ID[:16], Mode: worldexport.ModeWorld, WorldPVC: claim, TargetURL: url, TokenSecretName: secretName, Namespace: m.Namespace, ServiceAccount: "felis-restore", Image: m.Image, WorldsRoot: "/world", Deadline: 2 * time.Hour})
	if err != nil {
		return nil, t, "", "", err
	}
	job.Name = name
	job.Labels[LabelTransfer] = "true"
	job.Spec.Template.Labels[LabelTransfer] = "true"
	job.Spec.Template.Spec.Containers[0].Args = append(job.Spec.Template.Spec.Containers[0].Args,
		"--archive-raw", "--half-restored", string(halfRestored))
	m.pin(&job.Spec.Template.Spec, node)
	return job, t, secretName, token, nil
}

// pin leaves the Job unplaced when no controller is known.
func (m *Manager) pin(p *corev1.PodSpec, node string) {
	if node == "" {
		node = m.Controller
	}
	if node == "" {
		return
	}
	p.NodeSelector = map[string]string{placement.LabelIdentity: node}
}

func (m *Manager) restoreParams(ctx context.Context, p restore.JobParams) (restore.JobParams, error) {
	rec, err := m.Archive.Inspect(ctx, p.BackupRef)
	if err != nil {
		return p, err
	}
	if p.SHA256 != "" && p.SHA256 != rec.SHA256 {
		return p, fmt.Errorf("%w: %s: sha256 %s, recorded %s", backup.ErrCorrupt, p.BackupRef, rec.SHA256, p.SHA256)
	}
	t, url, token, err := m.Archive.Issue(p.Server, http.MethodGet, p.BackupRef, rec.SHA256, 2*time.Hour)
	if err != nil {
		return p, err
	}
	p.SourceURL, p.Token, p.TokenSecretName, p.SHA256, p.MaxBytes = url, token, transferTokenSecretName(t.ID), rec.SHA256, m.Archive.Limit
	if p.MaxBytes <= 0 {
		p.MaxBytes = archivetransfer.DefaultLimit
	}
	p.BackupPVC = ""
	return p, nil
}

func (m *Manager) CreateRestoreJob(ctx context.Context, p restore.JobParams) error {
	world, err := m.Resolve(ctx, p.Server)
	if err != nil {
		return err
	}
	p.WorldPVC = world.Claim
	p, err = m.restoreParams(ctx, p)
	if err != nil {
		return err
	}
	return restore.NewK8sJobs(&pinnedClient{Client: m.Client, node: world.Node, manager: m}).CreateRestoreJob(ctx, p)
}

type pinnedClient struct {
	client.Client
	node    string
	manager *Manager
}

func (c *pinnedClient) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	if j, ok := o.(*batchv1.Job); ok {
		c.manager.pin(&j.Spec.Template.Spec, c.node)
		j.Labels[LabelTransfer] = "true"
		j.Spec.Template.Labels[LabelTransfer] = "true"
	}
	return c.Client.Create(ctx, o, opts...)
}

// archiveDiscard replaces "true" in LabelArchivePending, so a failed backup stays listed here without holding the world.
const archiveDiscard = "discard"

// SettleBackups can be retried after a restart, because Jobs stay until their row is recorded.
func (m *Manager) SettleBackups(ctx context.Context) error {
	var list batchv1.JobList
	if err := m.Client.List(ctx, &list, client.InNamespace(m.Namespace), client.HasLabels{maintenance.LabelArchivePending}); err != nil {
		return err
	}
	var errs []error
	for i := range list.Items {
		j := &list.Items[i]
		var p pendingBackup
		if err := json.Unmarshal([]byte(j.Annotations[archivetransfer.Annotation]), &p); err != nil {
			errs = append(errs, err)
			continue
		}
		if !uploadEnded(j, time.Now()) {
			continue
		}
		if err := m.settleUpload(ctx, j, p); err != nil {
			errs = append(errs, err, m.releaseFailedUpload(ctx, j))
			continue
		}
		before := j.DeepCopy()
		delete(j.Labels, maintenance.LabelArchivePending)
		ttl := int32(600)
		j.Spec.TTLSecondsAfterFinished = &ttl
		if err := m.Client.Patch(ctx, j, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// settleUpload records the archive of a successful Job and deletes what a failed one stored.
func (m *Manager) settleUpload(ctx context.Context, job *batchv1.Job, p pendingBackup) error {
	if jobSucceeded(job) {
		return m.recordUpload(ctx, job, p)
	}
	return m.Archive.Delete(ctx, backup.ArchiveRef(p.Ticket.Ref))
}

// releaseFailedUpload frees the world of a failed Job whose stored file could not be deleted yet.
func (m *Manager) releaseFailedUpload(ctx context.Context, job *batchv1.Job) error {
	if jobSucceeded(job) || job.Labels[maintenance.LabelArchivePending] == archiveDiscard {
		return nil
	}
	before := job.DeepCopy()
	job.Labels[maintenance.LabelArchivePending] = archiveDiscard
	return m.Client.Patch(ctx, job, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func (m *Manager) recordUpload(ctx context.Context, job *batchv1.Job, p pendingBackup) error {
	rec, err := m.Archive.Receipt(ctx, p.Ticket.ID)
	if err != nil {
		return fmt.Errorf("backup %s awaits durable receipt: %w", job.Name, err)
	}
	if rec.Declined && p.Reason == backupjob.ReasonPreRestore {
		return nil
	}
	if rec.Ref != p.Ticket.Ref || rec.SHA256 == "" || rec.Size <= 0 || rec.Size > p.Ticket.Limit {
		return fmt.Errorf("invalid receipt for %s", job.Name)
	}
	if m.Record == nil {
		return errors.New("backup recorder unavailable")
	}
	return m.Record(ctx, Backup{
		ID: p.Ticket.ID, Server: p.Ticket.Server, Owner: p.Owner, Reason: p.Reason, Protect: p.Protect,
		TakenAt: job.CreationTimestamp.Time, Receipt: rec,
	})
}

// jobSucceeded accepts SuccessCriteriaMet, which a successful Job carries before the controller adds Complete.
func jobSucceeded(j *batchv1.Job) bool {
	return slices.ContainsFunc(j.Status.Conditions, func(c batchv1.JobCondition) bool {
		return c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobComplete || c.Type == batchv1.JobSuccessCriteriaMet)
	})
}

const podStopGrace = time.Minute

// uploadEnded waits up to podStopGrace for the pod of a failing Job to stop.
func uploadEnded(j *batchv1.Job, now time.Time) bool {
	return slices.ContainsFunc(j.Status.Conditions, func(c batchv1.JobCondition) bool {
		if c.Status != corev1.ConditionTrue {
			return false
		}
		switch c.Type {
		case batchv1.JobComplete, batchv1.JobSuccessCriteriaMet, batchv1.JobFailed:
			return true
		case batchv1.JobFailureTarget:
			return now.Sub(c.LastTransitionTime.Time) > podStopGrace
		}
		return false
	})
}

// RemoteArchiver snapshots remote PVCs while the reaper retains archive policy and local-path handling.
type RemoteArchiver struct {
	*backup.TarLocal
	Manager *Manager
}

// Retain a migration safety archive until its persistent lock is released.
func (a *RemoteArchiver) Delete(ctx context.Context, ref backup.ArchiveRef) error {
	var servers v1alpha1.MinecraftServerList
	if err := a.Manager.Client.List(ctx, &servers, client.InNamespace(a.Manager.Namespace)); err != nil {
		return err
	}
	for i := range servers.Items {
		op, err := readOperation(&servers.Items[i])
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && !op.Settled() && op.Backup.Ref == string(ref) {
			return fmt.Errorf("%w and still needs this archive", ErrBusy)
		}
	}
	return a.TarLocal.Delete(ctx, ref)
}

func (a *RemoteArchiver) Archive(ctx context.Context, server, pvc string) (backup.Archived, error) {
	m := a.Manager
	world, err := m.Resolve(ctx, server)
	if err != nil {
		return backup.Archived{}, err
	}
	if world.Claim != pvc {
		return backup.Archived{}, errors.New("active PVC changed")
	}
	id := randid.Hex(16)
	name := "reap-" + id[:16]
	j, t, secretName, token, err := m.uploadJob(server, pvc, world.Node, name, worldexport.HalfRestoredKeep)
	if err != nil {
		return backup.Archived{}, err
	}
	if err = m.createJobWithSecret(ctx, j, secretName, worldexport.TokenSecretKey, token); err != nil {
		return backup.Archived{}, err
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		var job batchv1.Job
		err = m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: name}, &job)
		if apierrors.IsNotFound(err) {
			return backup.Archived{}, err
		}
		if err == nil && uploadEnded(&job, time.Now()) {
			return m.collectArchive(ctx, &job, t)
		}
		select {
		case <-ctx.Done():
			return backup.Archived{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// collectArchive deletes an archive it cannot return.
func (m *Manager) collectArchive(ctx context.Context, job *batchv1.Job, t archivetransfer.Ticket) (backup.Archived, error) {
	rec, err := m.Archive.Receipt(ctx, t.ID)
	if err == nil && (rec.Ref != t.Ref || rec.SHA256 == "" || rec.Size <= 0) {
		err = fmt.Errorf("invalid receipt for %s", job.Name)
	}
	if err != nil && !jobSucceeded(job) {
		err = errors.New("remote archive Job failed")
	}
	if err != nil {
		return backup.Archived{}, errors.Join(err, m.Archive.Delete(ctx, backup.ArchiveRef(t.Ref)))
	}
	// Delete the finished Job so its pod releases the world volume; the Job's TTL covers a failed delete.
	_ = m.Client.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground))
	return backup.Archived{Ref: backup.ArchiveRef(rec.Ref), Size: rec.Size, SHA256: rec.SHA256}, nil
}
