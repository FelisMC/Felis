package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/metrics"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// apiMetricsHandler exposes API-process counters; operator metrics are served separately.
var (
	apiRegistry       = prometheus.NewRegistry()
	apiMetricsHandler = newAPIMetricsHandler(apiRegistry)
)

func newAPIMetricsHandler(reg *prometheus.Registry) http.Handler {
	_ = metrics.Register(reg)
	reg.MustRegister(httpRequestsTotal, httpRequestDuration,
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError, ErrorLog: log.Default()})
}

// MetricsHandler serves the API process's metrics on a listener of its own.
func MetricsHandler() http.Handler { return apiMetricsHandler }

func RegisterStorePool(db *sql.DB) error {
	return apiRegistry.Register(collectors.NewDBStatsCollector(db, "felis"))
}

type settingGetter interface {
	GetSetting(ctx context.Context, key string) ([]byte, error)
}

// RegisterDBBackupStatus exports the newest backup of each label that felis db backup recorded.
func RegisterDBBackupStatus(settings settingGetter) error {
	return apiRegistry.Register(metrics.DBBackupCollector(func(ctx context.Context) ([]metrics.BackupStamp, error) {
		st, err := recordedDBBackup(ctx, settings)
		if err != nil || st == nil {
			return nil, err
		}
		return backupStamps(*st), nil
	}))
}

// recordedDBBackup returns the status felis db backup last recorded, or nil when none has.
func recordedDBBackup(ctx context.Context, settings settingGetter) (*dbbackup.Status, error) {
	raw, err := settings.GetSetting(ctx, dbbackup.StatusKey)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st dbbackup.Status
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// backupStamps keeps the newest entry of each label.
func backupStamps(st dbbackup.Status) []metrics.BackupStamp {
	seen := map[string]bool{}
	var out []metrics.BackupStamp
	add := func(s metrics.BackupStamp) {
		if s.Label == "" || seen[s.Label] {
			return
		}
		seen[s.Label] = true
		out = append(out, s)
	}
	add(metrics.BackupStamp{Label: st.Label, At: st.At, Size: st.SizeBytes})
	for _, b := range st.Bundles {
		add(metrics.BackupStamp{Label: b.Label, At: b.Created, Size: b.Size})
	}
	return out
}

// handleMetrics is internal-only and tokenless for Prometheus scrapes.
func handleMetrics(w http.ResponseWriter, r *http.Request) {
	apiMetricsHandler.ServeHTTP(w, r)
}
