package store

import (
	"context"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/migueljfsc/wtc/internal/model"
)

// Metrics are the instruments of this database: its size and its connections.
func (s *Store) Metrics() []prometheus.Collector {
	return []prometheus.Collector{
		sizeCollector{s, prometheus.NewDesc("wtc_db_size_bytes",
			"Database size in bytes, as of the scrape.", []string{"backend"}, nil)},
		collectors.NewDBStatsCollector(s.readDB.DB, "read"),
		collectors.NewDBStatsCollector(s.writeDB.DB, "write"),
	}
}

type sizeCollector struct {
	store *Store
	desc  *prometheus.Desc
}

func (c sizeCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c sizeCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if n, err := c.store.SizeBytes(ctx); err == nil {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(n), c.store.Backend())
	}
}

// Flow is a kind of change that happens to a service in an environment. Either can be "".
type Flow struct {
	Kind         model.Kind
	Env, Service string
}

// Flows lists what has happened since a moment.
func (s *Store) Flows(ctx context.Context, since time.Time) ([]Flow, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT kind, env, service FROM events WHERE ts >= ?`, model.FormatTS(since))
	if err != nil {
		return nil, fmt.Errorf("flows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Flow
	for rows.Next() {
		var f Flow
		if err := rows.Scan(&f.Kind, &f.Env, &f.Service); err != nil {
			return nil, fmt.Errorf("flows: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
