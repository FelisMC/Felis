// Package backupjob enqueues world-backup Jobs that archive data and record their database rows.
package backupjob

import (
	"context"
	"errors"
	"time"

	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/randid"
)

// ErrAlreadyExists is treated as a successful enqueue on a Job-name collision.
var ErrAlreadyExists = errors.New("backup: job already exists")

type Jobs interface {
	// CreateBackupJob returns ErrAlreadyExists on a name collision.
	CreateBackupJob(ctx context.Context, p JobParams) error
}

// Config requires Image and BackupPVC; callers leave the executor unavailable when either is missing.
type Config struct {
	ResolveWorld placement.Resolver
	Namespace    string
	// ServiceAccount needs no Kubernetes API grants; database access comes from the mounted config Secret.
	ServiceAccount string
	Image          string
	BackupPVC      string
	// ConfigSecret includes the database URL required to record the backup row.
	ConfigSecret string
	ConfigMount  string
	// BackupRoot must equal archive.local_path because stored archive references are absolute.
	BackupRoot string
	WorldsRoot string
	// WorldBytes is the last measured size of a server's world, zero when unknown.
	WorldBytes func(ctx context.Context, server string) int64
	CPULimit   string
	MemLimit   string
	// Root with DAC_OVERRIDE reads private game-owned files; omit zero FSGroup to avoid changing volume ownership.
	RunAsUser        int64
	RunAsGroup       int64
	FSGroup          int64
	TTLAfterFinished time.Duration
}

const (
	defaultNamespace      = "minecraft"
	defaultServiceAccount = "felis-restore"
	defaultConfigSecret   = "felis-config"
	defaultConfigMount    = "/etc/felis"
	defaultBackupRoot     = "/backups"
	defaultWorldsRoot     = "/world"
	defaultCPULimit       = "1"
	defaultMemLimit       = "1Gi"
	defaultTTL            = maintenance.JobHistory
)

func (c Config) withDefaults() Config {
	if c.Namespace == "" {
		c.Namespace = defaultNamespace
	}
	if c.ServiceAccount == "" {
		c.ServiceAccount = defaultServiceAccount
	}
	if c.ConfigSecret == "" {
		c.ConfigSecret = defaultConfigSecret
	}
	if c.ConfigMount == "" {
		c.ConfigMount = defaultConfigMount
	}
	if c.BackupRoot == "" {
		c.BackupRoot = defaultBackupRoot
	}
	if c.WorldsRoot == "" {
		c.WorldsRoot = defaultWorldsRoot
	}
	if c.CPULimit == "" {
		c.CPULimit = defaultCPULimit
	}
	if c.MemLimit == "" {
		c.MemLimit = defaultMemLimit
	}
	if c.TTLAfterFinished <= 0 {
		c.TTLAfterFinished = defaultTTL
	}
	return c
}

type Backuper struct {
	Jobs   Jobs
	Config Config
}

// Backup returns after enqueueing with a fresh Job name so completed Jobs awaiting TTL cleanup cannot absorb a new request.
func (b *Backuper) Backup(ctx context.Context, serverName, formerOwner string) error {
	p, err := b.jobParams(ctx, serverName, formerOwner)
	if err != nil {
		return err
	}
	return b.enqueue(ctx, p)
}

func (b *Backuper) BackupThenRestore(ctx context.Context, serverName, formerOwner, backupID, backupRef, backupSHA256 string) error {
	p, err := b.jobParams(ctx, serverName, formerOwner)
	if err != nil {
		return err
	}
	p.RestoreRef, p.RestoreBackupID, p.RestoreSHA256 = backupRef, backupID, backupSHA256
	return b.enqueue(ctx, p)
}

// BackupScheduled uses separate keep limits so scheduled points do not displace manual backups.
func (b *Backuper) BackupScheduled(ctx context.Context, serverName, formerOwner string) error {
	p, err := b.jobParams(ctx, serverName, formerOwner)
	if err != nil {
		return err
	}
	p.Scheduled = true
	return b.enqueue(ctx, p)
}

// BackupReplica copies a world at rest off its node.
func (b *Backuper) BackupReplica(ctx context.Context, serverName, formerOwner string) error {
	p, err := b.jobParams(ctx, serverName, formerOwner)
	if err != nil {
		return err
	}
	p.Replica = true
	return b.enqueue(ctx, p)
}

// BackupLive copies the frozen world first and returns the Job name; the API restores saving after the copy exits.
func (b *Backuper) BackupLive(ctx context.Context, serverName, formerOwner, reason string) (string, error) {
	p, err := b.jobParams(ctx, serverName, formerOwner)
	if err != nil {
		return "", err
	}
	p.Live = true
	p.Scheduled, p.Replica = reason == ReasonScheduled, reason == ReasonReplica
	if err := b.Jobs.CreateBackupJob(ctx, p); err != nil {
		return "", err
	}
	return p.JobName, nil
}

func (b *Backuper) enqueue(ctx context.Context, p JobParams) error {
	if err := b.Jobs.CreateBackupJob(ctx, p); !errors.Is(err, ErrAlreadyExists) {
		return err
	}
	return nil
}

func (b *Backuper) jobParams(ctx context.Context, serverName, formerOwner string) (JobParams, error) {
	cfg := b.Config.withDefaults()
	worldPVC := naming.WorldPVCName(serverName)
	if cfg.ResolveWorld != nil {
		w, err := cfg.ResolveWorld(ctx, serverName)
		if err != nil {
			return JobParams{}, err
		}
		worldPVC = w.Claim
	}
	var size int64
	if cfg.WorldBytes != nil {
		size = cfg.WorldBytes(ctx, serverName)
	}
	return JobParams{
		Server:           serverName,
		JobName:          BackupJobName(serverName) + "-" + randid.Hex(4),
		FormerOwner:      formerOwner,
		TakenAt:          time.Now(),
		WorldPVC:         worldPVC,
		BackupPVC:        cfg.BackupPVC,
		Namespace:        cfg.Namespace,
		ServiceAccount:   cfg.ServiceAccount,
		Image:            cfg.Image,
		ConfigSecret:     cfg.ConfigSecret,
		ConfigMount:      cfg.ConfigMount,
		BackupRoot:       cfg.BackupRoot,
		WorldsRoot:       cfg.WorldsRoot,
		Deadline:         backup.JobDeadline(size),
		CPULimit:         cfg.CPULimit,
		MemLimit:         cfg.MemLimit,
		RunAsUser:        cfg.RunAsUser,
		RunAsGroup:       cfg.RunAsGroup,
		FSGroup:          cfg.FSGroup,
		TTLAfterFinished: cfg.TTLAfterFinished,
	}, nil
}
