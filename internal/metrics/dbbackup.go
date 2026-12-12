package metrics

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// BackupStamp is the newest control-plane database backup of one label.
type BackupStamp struct {
	Label string
	At    time.Time
	Size  int64
}

var (
	dbBackupAtDesc = prometheus.NewDesc(namespace+"_db_backup_last_success_timestamp_seconds",
		"Unix time of the newest successful control-plane database backup, by label.", []string{"label"}, nil)
	dbBackupSizeDesc = prometheus.NewDesc(namespace+"_db_backup_last_size_bytes",
		"Size of the newest control-plane database backup bundle, by label.", []string{"label"}, nil)
)

const dbBackupReadTimeout = 5 * time.Second

type dbBackupCollector struct {
	read func(context.Context) ([]BackupStamp, error)
}

// DBBackupCollector reads the recorded backups on every scrape; read must return each label once.
func DBBackupCollector(read func(context.Context) ([]BackupStamp, error)) prometheus.Collector {
	return dbBackupCollector{read: read}
}

func (c dbBackupCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- dbBackupAtDesc
	ch <- dbBackupSizeDesc
}

func (c dbBackupCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), dbBackupReadTimeout)
	defer cancel()
	stamps, err := c.read(ctx)
	if err != nil {
		ch <- prometheus.NewInvalidMetric(dbBackupAtDesc, err)
		return
	}
	for _, s := range stamps {
		ch <- prometheus.MustNewConstMetric(dbBackupAtDesc, prometheus.GaugeValue, float64(s.At.Unix()), s.Label)
		ch <- prometheus.MustNewConstMetric(dbBackupSizeDesc, prometheus.GaugeValue, float64(s.Size), s.Label)
	}
}
