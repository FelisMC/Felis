// Package distributed extends the existing Job executors with archive transport and stopped migration.
package distributed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
	// troubledSince is when an operation, by ID, first met its passing errors; only ReconcileMigrations uses it.
	troubledSince map[string]time.Time
}

func (m *Manager) CreateBackupJob(ctx context.Context, p backupjob.JobParams) error {
	world, err := m.Resolve(ctx, p.Server)
	if err != nil {
		return err
	}
	reason := backupjob.ReasonManual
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
	if backupjob.SkipsEmptyWorld(reason) {
		upload := &job.Spec.Template.Spec.Containers[0]
		upload.Args = append(upload.Args, "--skip-empty")
	}
	if p.Deadline > 0 {
		job.Spec.ActiveDeadlineSeconds = new(int64(p.Deadline / time.Second))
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
	if p.Live {
		job.Labels[maintenance.LabelWorldCopied] = maintenance.WorldCopyUnconfirmed
	}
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
		if !apierrors.IsAlreadyExists(err) {
			m.deleteDetached(ctx, job)
		}
		m.deleteDetached(ctx, secret)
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
			m.deleteDetached(ctx, job)
			m.deleteDetached(ctx, secret)
			return err
		}
	}
	return nil
}

// deleteDetached also works after the caller has gone; a Job may exist although its creation returned an error.
func (m *Manager) deleteDetached(ctx context.Context, o client.Object) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = m.Client.Delete(ctx, o, client.PropagationPolicy(metav1.DeletePropagationBackground))
}

func (m *Manager) uploadJob(server, claim, node, name string, halfRestored worldexport.HalfRestored) (*batchv1.Job, archivetransfer.Ticket, string, string, error) {
	t, url, token, err := m.Archive.Issue(server, http.MethodPut, "", "", backup.MaxJobDeadline)
	if err != nil {
		return nil, t, "", "", err
	}
	secretName := transferTokenSecretName(t.ID)
	job, err := worldexport.ExportJob(worldexport.JobParams{Server: server, ID: t.ID[:16], Mode: worldexport.ModeWorld, WorldPVC: claim, TargetURL: url, TokenSecretName: secretName, Namespace: m.Namespace, ServiceAccount: "felis-restore", Image: m.Image, WorldsRoot: "/world", Deadline: backup.MaxJobDeadline})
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

// archiveDigest checks only that an archive with a recorded digest exists, because its restore Job verifies the download; any other archive is read in full.
func (m *Manager) archiveDigest(ctx context.Context, ref, recorded string) (string, error) {
	if recorded == "" {
		rec, err := m.Archive.Inspect(ctx, ref)
		return rec.SHA256, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := m.Archive.Size(ctx, filepath.Base(ref))
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%w: %s is missing", backup.ErrCorrupt, ref)
	}
	return recorded, err
}

func (m *Manager) restoreParams(ctx context.Context, p restore.JobParams) (restore.JobParams, error) {
	sum, err := m.archiveDigest(ctx, p.BackupRef, p.SHA256)
	if err != nil {
		return p, err
	}
	t, url, token, err := m.Archive.Issue(p.Server, http.MethodGet, p.BackupRef, sum, backup.MaxJobDeadline)
	if err != nil {
		return p, err
	}
	p.SourceURL, p.Token, p.TokenSecretName, p.SHA256, p.MaxBytes = url, token, transferTokenSecretName(t.ID), sum, m.Archive.Limit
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

// Create refuses a restore Job unless something holds its world until the Job itself does.
func (c *pinnedClient) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	j, ok := o.(*batchv1.Job)
	if !ok {
		return c.Client.Create(ctx, o, opts...)
	}
	c.manager.pin(&j.Spec.Template.Spec, c.node)
	j.Labels[LabelTransfer] = "true"
	j.Spec.Template.Labels[LabelTransfer] = "true"
	ctx, cancel := context.WithTimeout(ctx, holdMargin)
	defer cancel()
	if err := c.manager.heldForRestore(ctx, j.Labels[maintenance.LabelServer]); err != nil {
		return err
	}
	err := c.Client.Create(ctx, o, opts...)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		c.manager.deleteUnclearRestore(ctx, j)
	}
	return err
}

// Delete also works after the caller has gone, because it cleans up after a failed creation.
func (c *pinnedClient) Delete(ctx context.Context, o client.Object, opts ...client.DeleteOption) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return c.Client.Delete(ctx, o, opts...)
}

// deleteUnclearRestore removes a restore Job that exists although its creation failed, recognised by the ticket address in its arguments.
func (m *Manager) deleteUnclearRestore(ctx context.Context, job *batchv1.Job) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var stored batchv1.Job
	if m.Client.Get(ctx, client.ObjectKeyFromObject(job), &stored) != nil {
		return
	}
	if !slices.Equal(stored.Spec.Template.Spec.Containers[0].Args, job.Spec.Template.Spec.Containers[0].Args) {
		return
	}
	_ = m.Client.Delete(ctx, &stored, client.Preconditions{UID: &stored.UID}, client.PropagationPolicy(metav1.DeletePropagationBackground))
}

// ErrWorldReleased means the server was started, or the hold on its world ran out, before the restore Job was created.
var ErrWorldReleased = errors.New("the server was started or its world was released before the restore could begin")

// holdMargin bounds the creation of a restore Job, and the hold on the world must last at least as long.
const holdMargin = 30 * time.Second

func (m *Manager) heldForRestore(ctx context.Context, server string) error {
	var s v1alpha1.MinecraftServer
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
		return err
	}
	if s.Status.Ready || (s.Spec.DesiredState != "" && s.Spec.DesiredState != v1alpha1.DesiredStopped) {
		return ErrWorldReleased
	}
	var jobs batchv1.JobList
	if err := m.Client.List(ctx, &jobs, client.InNamespace(m.Namespace), client.MatchingLabels{maintenance.LabelServer: server}); err != nil {
		return err
	}
	kind, held := maintenance.Holder(server, s.Annotations, jobs.Items, time.Now().Add(holdMargin))
	if !held || kind != maintenance.KindRestore {
		return ErrWorldReleased
	}
	return nil
}

// restoreError returns backup.ErrCorrupt when the failed Job of a restore found its archive damaged.
func (m *Manager) restoreError(ctx context.Context, job *batchv1.Job) error {
	var pods corev1.PodList
	if err := m.Client.List(ctx, &pods, client.InNamespace(m.Namespace), client.MatchingLabels{batchv1.JobNameLabel: job.Name}); err != nil {
		return err
	}
	for i := range pods.Items {
		for _, c := range pods.Items[i].Status.ContainerStatuses {
			if t := c.State.Terminated; t != nil && t.ExitCode == maintenance.ExitCorruptArchive {
				return fmt.Errorf("%w: the restore found it damaged", backup.ErrCorrupt)
			}
		}
	}
	return errors.New("target restore or read-back verification failed")
}

// archiveDiscard replaces "true" in LabelArchivePending, so a failed backup stays listed here without holding the world.
const archiveDiscard = "discard"

// SettleBackups can be retried after a restart, because Jobs stay until their row is recorded and the restore behind them is settled.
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
		if jobSucceeded(j) && j.Labels[maintenance.LabelWorldCopied] == maintenance.WorldCopyUnconfirmed {
			errs = append(errs, m.dropUnconfirmable(ctx, j, p.Ticket.Server))
			continue
		}
		if err := m.settleUpload(ctx, j, p); err != nil {
			errs = append(errs, err, m.releaseFailedUpload(ctx, j))
			continue
		}
		before := j.DeepCopy()
		delete(j.Labels, maintenance.LabelArchivePending)
		if !maintenance.RestorePending(j) {
			keep := maintenance.JobHistory
			if j.Labels[backupjob.LabelReason] == backupjob.ReasonReplica {
				keep = maintenance.ReplicaHistory
			}
			j.Spec.TTLSecondsAfterFinished = new(maintenance.TTLAfter(j, time.Now(), keep))
		}
		if err := m.Client.Patch(ctx, j, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// dropUnconfirmable gives up the copy of a running server once the freeze that felis-api confirms it with is gone.
func (m *Manager) dropUnconfirmable(ctx context.Context, job *batchv1.Job, server string) error {
	var ms v1alpha1.MinecraftServer
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &ms)
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	if err == nil && ms.Annotations[v1alpha1.AnnotationLiveBackup] != "" {
		return nil
	}
	before := job.DeepCopy()
	job.Labels[maintenance.LabelWorldCopied] = "true"
	job.Annotations[maintenance.AnnotationBackupDropped] = maintenance.BackupDroppedSavingResumed
	// The lock keeps a copy that was confirmed after this Job was listed.
	return m.Client.Patch(ctx, job, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

// settleUpload records the archive of a successful Job and deletes what a failed or abandoned one stored.
func (m *Manager) settleUpload(ctx context.Context, job *batchv1.Job, p pendingBackup) error {
	if jobSucceeded(job) && job.Annotations[maintenance.AnnotationBackupDropped] == "" {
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
	if rec.Declined {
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

// NeedsArchive reports whether a migration or failover that has not ended restores from the archive ref.
func (m *Manager) NeedsArchive(ctx context.Context, ref string) (bool, error) {
	var servers v1alpha1.MinecraftServerList
	if err := m.Client.List(ctx, &servers, client.InNamespace(m.Namespace)); err != nil {
		return false, err
	}
	for i := range servers.Items {
		op, err := readOperation(&servers.Items[i])
		if err != nil && !errors.Is(err, ErrNotFound) {
			return false, err
		}
		if err == nil && !op.Settled() && op.Backup.Ref == ref {
			return true, nil
		}
	}
	return false, nil
}

// Retain a migration safety archive until its persistent lock is released.
func (a *RemoteArchiver) Delete(ctx context.Context, ref backup.ArchiveRef) error {
	needed, err := a.Manager.NeedsArchive(ctx, string(ref))
	if err != nil {
		return err
	}
	if needed {
		return fmt.Errorf("%w and still needs this archive", ErrBusy)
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
			return backup.Archived{}, errors.Join(ctx.Err(), m.dropUpload(ctx, j, t.Ref))
		case <-ticker.C:
		}
	}
}

// dropUpload ends an abandoned transfer and removes the archive it may have stored.
func (m *Manager) dropUpload(ctx context.Context, job *batchv1.Job, ref string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := m.Client.Delete(ctx, job, client.PropagationPolicy(metav1.DeletePropagationBackground))
	return errors.Join(client.IgnoreNotFound(err), m.Archive.Delete(ctx, backup.ArchiveRef(ref)))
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
	return backup.Archived{Ref: backup.ArchiveRef(rec.Ref), Size: rec.Size, SHA256: rec.SHA256, SkippedCount: rec.SkippedEntries, Software: rec.Software}, nil
}
