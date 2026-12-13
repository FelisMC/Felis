package api

import (
	"felis.lolicon.best/internal/backupjob"
)

var _ ScheduledBackuper = (*backupjob.Backuper)(nil)
