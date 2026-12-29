package watchdog

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"felis.lolicon.best/internal/offsite"
)

const (
	storeFullFor = 10 * time.Minute
	// maxNamedServers keeps the summary within maxSummaryRunes.
	maxNamedServers = 8
)

// CorruptBackupServers names the servers with a kept world backup that failed verification.
func CorruptBackupServers(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT DISTINCT server_name FROM world_backups
		 WHERE status = 'present' AND corrupt_at IS NOT NULL ORDER BY server_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func CorruptBackupsFinding(servers []string) *Finding {
	if len(servers) == 0 {
		return nil
	}
	named := servers[:min(len(servers), maxNamedServers)]
	list, listEN := strings.Join(named, "、"), strings.Join(named, ", ")
	if more := len(servers) - len(named); more > 0 {
		list += fmt.Sprintf(" 等 %d 台", len(servers))
		listEN += fmt.Sprintf(" and %d more", more)
	}
	return &Finding{
		Key: "backup-corrupt", Severity: Warning,
		Summary:   "以下服务器的世界备份中有已损坏的备份，无法用于恢复：" + list,
		SummaryEN: "these servers have a damaged world backup, which cannot be restored: " + listEN,
		Hint:      "the server's backup list or the panel's Archives page marks it Corrupt; create a new backup or save an intact off-site copy before it expires, then delete it (https://docs.felismc.com/en/operations/backup#store-maintenance)",
		HintZH:    "服务器的备份列表与面板的「归档」页面会将其标为「已损坏」；请在其过期前创建新的备份或保存完好的异地副本，然后将其删除（https://docs.felismc.com/operations/backup#store-maintenance）",
	}
}

// StoredBackupBytes is what the kept world backups take up, counted as the storage cap counts it.
func StoredBackupBytes(ctx context.Context, db *sql.DB) (n int64, err error) {
	err = db.QueryRowContext(ctx, `SELECT COALESCE(sum(size_bytes), 0) FROM world_backups WHERE status = 'present'`).Scan(&n)
	return n, err
}

// BackupStoreFinding warns once the world backups reach limit bytes; a limit of 0 is no cap.
func BackupStoreFinding(stored, limit int64) *Finding {
	if limit <= 0 || stored < limit {
		return nil
	}
	used, most := offsite.HumanBytes(stored), offsite.HumanBytes(limit)
	return &Finding{
		Key: "backup-store-full", Severity: Warning, For: storeFullFor,
		Summary:   fmt.Sprintf("世界备份已达到备份存储上限（%s / %s）：手动备份与计划任务备份已暂停，自动备份仅在可以替换同一服务器的旧备份时创建", used, most),
		SummaryEN: fmt.Sprintf("the world backups have reached the backup store cap (%s of %s): manual backups and those of scheduled tasks are paused, and an automatic backup is made only where it replaces an older one of the same server", used, most),
		Hint:      "in the panel's retention settings raise the backup store cap or lower the number of backups kept per server, or delete backups (https://docs.felismc.com/en/operations/backup#retention)",
		HintZH:    "在面板的「备份与审计保留」中提高备份存储上限，或减少每台服务器保留的份数，也可以删除部分备份（https://docs.felismc.com/operations/backup#retention）",
	}
}
