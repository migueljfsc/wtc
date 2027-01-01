package server

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

const (
	// countedWithin is how late a change may arrive to be counted. Older ones are
	// history that a poller reads, and would look like a burst.
	countedWithin = 24 * time.Hour
	// flowsWindow is how far back the server looks for the series to begin with.
	flowsWindow = 90 * 24 * time.Hour

	// reportsEvery is how old the numbers from the ledger can get. If they take long,
	// they get older, so that this never costs more than a small part of a CPU.
	reportsEvery = time.Minute
	reportsShare = 20
	// reportsWait is how long a scrape waits for new numbers before it takes the ones
	// from before. Prometheus gives up after 10 seconds, unless told otherwise.
	reportsWait = 5 * time.Second
	reportsMax  = 2 * time.Minute

	doraPeriod = 30 * 24 * time.Hour
)

// Metrics serves /metrics without asking for a token.
func (s *Server) Metrics() http.Handler { return s.metrics }

// instrument sets up the metrics of this server.
func (s *Server) instrument() http.Handler {
	build := gauge("wtc_build_info", "Always 1, with the version that runs.", "version", "goversion")
	build.WithLabelValues(s.version, runtime.Version()).Set(1)

	own := prometheus.NewRegistry()
	own.MustRegister(build, pollers{s}, &reports{of: s.reports(), log: s.logReport, running: s.running})
	own.MustRegister(s.store.Metrics()...)

	begin := func(c *prometheus.CounterVec, sources ...model.Source) {
		for _, source := range sources {
			c.WithLabelValues(string(source))
		}
	}
	engines := []model.Source{model.SourceFlux, model.SourceArgoCD}
	senders := []model.Source{model.SourceFlux, model.SourceArgoCD, model.SourceGitHub, model.SourceGitLab, model.SourceGeneric, model.SourceAlertmanager}
	begin(metrics.Suppressed, engines...)
	begin(metrics.Filtered, engines...)
	begin(metrics.Refused, senders...)
	begin(metrics.Ingested, senders...)
	begin(metrics.Ingested, model.SourceHelm, model.SourceKubectl, model.SourceTerraform, model.SourceManual) // through /ingest/generic
	for name := range s.mappers {
		for _, c := range []*prometheus.CounterVec{metrics.Refused, metrics.Ingested, metrics.MappingErrors} {
			begin(c, model.Source(name))
		}
	}
	flows, err := s.store.Flows(s.running, time.Now().Add(-flowsWindow))
	if err != nil {
		s.log.Error("metrics: earlier changes", "error", err)
	}
	for _, f := range flows {
		s.foresee(f)
	}
	s.store.OnChange(func(e model.Event, _ bool) { s.count(e, time.Now()) })
	return metrics.Handler(own)
}

func (s *Server) logReport(name string, err error) {
	if s.running.Err() == nil { // else it was cut short
		s.log.Error("metrics: report", "report", name, "error", err)
	}
}

// foresee creates the series that a change can count towards, and returns its labels.
// Prometheus can't tell the first event of a series from one that had always been
// there, and many services deploy less often than wtc restarts. What rarely happens to
// wtc itself is treated alike.
func (s *Server) foresee(f store.Flow) (labels []string, ok bool) {
	outcomes := []model.Status{model.StatusSucceeded, model.StatusFailed}
	switch f.Kind {
	case model.KindAlert, model.KindReconcile:
		return nil, false
	case model.KindMerge, model.KindPush:
		outcomes = outcomes[:1]
	case model.KindDeploy:
		outcomes = append(outcomes, model.StatusDegraded)
	}
	env := f.Env
	if s.previews.Match(env) {
		env = "preview" // there's no end to them
	}
	labels = []string{string(f.Kind), env, f.Service}
	for _, o := range outcomes {
		if _, err := metrics.Changes.GetMetricWithLabelValues(append(slices.Clone(labels), string(o))...); err != nil {
			return nil, false // not UTF-8
		}
	}
	return labels, true
}

// count adds a change to the metrics when it comes to an end. It runs on the writer.
func (s *Server) count(e model.Event, now time.Time) {
	if e.Status == model.StatusStarted || now.Sub(e.TS) > countedWithin {
		return
	}
	labels, ok := s.foresee(store.Flow{Kind: e.Kind, Env: e.Env, Service: e.Service})
	if !ok {
		return
	}
	metrics.Changes.WithLabelValues(append(slices.Clone(labels), string(e.Status))...).Inc()
	if e.DurationMS != nil && e.Status == model.StatusSucceeded {
		metrics.ChangeDuration.WithLabelValues(labels...).Observe(float64(*e.DurationMS) / 1000)
	}
}

func gauge(name, help string, labels ...string) *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
}

// add leaves out what Prometheus doesn't accept as a label.
func add(to *prometheus.GaugeVec, n float64, labels ...string) {
	if g, err := to.GetMetricWithLabelValues(labels...); err == nil {
		g.Add(n)
	}
}

func seconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }

// pollers says how the pollers are doing right now.
type pollers struct{ s *Server }

// Describe sends nothing, since not every server has pollers.
func (pollers) Describe(chan<- *prometheus.Desc) {}

func (p pollers) Collect(ch chan<- prometheus.Metric) {
	failing := gauge("wtc_poll_failing_repos", "Repos that the latest sweep couldn't read, per source.", "source")
	every := gauge("wtc_poll_interval_seconds", "Time between two sweeps, per source.", "source")
	for _, h := range p.s.polls.Health() {
		add(failing, float64(len(h.Repos)), h.Source)
		add(every, h.Every.Seconds(), h.Source)
	}
	failing.Collect(ch)
	every.Collect(ch)
}

// report is a part of the numbers that come from the ledger.
type report struct {
	name string
	read func(ctx context.Context, now time.Time) ([]prometheus.Collector, error)
}

// try reads the numbers. A mistake in our code doesn't stop the server, as it wouldn't
// in a request either.
func (r report) try(ctx context.Context, now time.Time) (found []prometheus.Collector, err error) {
	defer func() {
		if p := recover(); p != nil {
			found, err = nil, fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return r.read(ctx, now)
}

// reports serves the numbers from the ledger. They take some reading, so it happens
// when somebody asks, and not for every scrape.
type reports struct {
	of      []report
	log     func(name string, err error)
	running context.Context // the server

	mu      sync.Mutex
	next    time.Time              // when to read them again
	numbers []prometheus.Collector // from the last time
	busy    chan struct{}          // closed when they are read; nil if nobody does
}

// Describe sends nothing: which series there are depends on the ledger.
func (r *reports) Describe(chan<- *prometheus.Desc) {}

func (r *reports) Collect(ch chan<- prometheus.Metric) {
	r.mu.Lock()
	if r.busy == nil && !time.Now().Before(r.next) {
		r.busy = make(chan struct{})
		go r.refresh(r.busy)
	}
	busy := r.busy
	r.mu.Unlock()
	if busy != nil {
		select {
		case <-busy:
		case <-time.After(reportsWait):
		}
	}
	r.mu.Lock()
	numbers := r.numbers
	r.mu.Unlock()
	for _, n := range numbers {
		n.Collect(ch)
	}
}

func (r *reports) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(r.running, reportsMax)
	defer cancel()
	took := gauge("wtc_report_duration_seconds", "How long it took to read this part of the numbers from the ledger.", "report")
	success := gauge("wtc_report_success", "Whether this part of the numbers could be read. If not, its metrics are missing.", "report")
	read := gauge("wtc_report_timestamp_seconds", "Unix time of the numbers from the ledger.")
	numbers := []prometheus.Collector{took, success, read}

	began := time.Now()
	read.WithLabelValues().Set(seconds(began))
	for _, part := range r.of {
		start := time.Now()
		found, err := part.try(ctx, start.UTC())
		took.WithLabelValues(part.name).Set(time.Since(start).Seconds())
		if err != nil {
			success.WithLabelValues(part.name).Set(0)
			r.log(part.name, err)
			continue
		}
		success.WithLabelValues(part.name).Set(1)
		numbers = append(numbers, found...)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.numbers, r.busy = numbers, nil
	r.next = began.Add(max(reportsEvery, reportsShare*time.Since(began)))
	close(done)
}

func (s *Server) reports() []report {
	return []report{
		{"deployments", s.deploymentMetrics},
		{"pending", s.inTurn(s.pendingMetrics)},
		{"overdue", s.inTurn(s.overdueMetrics)},
		{"dora", s.inTurn(s.doraMetrics)},
		{"doctor", s.doctorMetrics},
	}
}

// deploymentMetrics tells what runs where, and what doesn't work.
func (s *Server) deploymentMetrics(ctx context.Context, _ time.Time) ([]prometheus.Collector, error) {
	matrix, err := query.VersionMatrix(ctx, s.store, s.commits(ctx), nil, time.Time{}, store.AggScope{}, s.previews)
	if err != nil {
		return nil, err
	}
	outcomes, err := s.store.LatestOutcomes(ctx)
	if err != nil {
		return nil, err
	}
	info := gauge("wtc_deployment_info", "Always 1, with the version of a service that runs in an environment. More than one series when its clusters differ.", "env", "service", "version")
	at := gauge("wtc_deployment_timestamp_seconds", "Unix time of the latest deploy that worked.", "env", "service")
	failed := gauge("wtc_deployment_failed", "1 when the latest deploy failed or broke afterwards, on any cluster, else 0.", "env", "service")
	order := gauge("wtc_environment_order", "Place of an environment in the promotion order, from 1. Those without a place come last.", "env")
	envs := query.Stages(matrix.Envs, s.configView.EnvOrder)
	for _, env := range slices.Sorted(slices.Values(matrix.Envs)) {
		if !slices.Contains(envs, env) {
			envs = append(envs, env)
		}
	}
	for i, env := range envs {
		add(order, float64(i+1), env)
	}
	for _, row := range matrix.Services {
		for env, cell := range row.Cells {
			for _, v := range cell.Versions {
				add(info, 1, env, row.Service, v)
			}
			add(at, seconds(cell.TS), env, row.Service)
			add(failed, 0, env, row.Service)
		}
	}
	for i, e := range outcomes { // newest first
		if e.Kind == model.KindRemoval || !e.Status.Broken() || s.previews.Match(e.Env) {
			continue
		}
		if slices.ContainsFunc(outcomes[:i], func(o model.Event) bool {
			return o.Env == e.Env && o.Service == e.Service && (o.Cluster == "" || e.Cluster == "") && !o.Status.Broken()
		}) {
			continue // one of them doesn't say where, so it can be the same place
		}
		if g, err := failed.GetMetricWithLabelValues(e.Env, e.Service); err == nil {
			g.Set(1)
		}
	}
	return []prometheus.Collector{info, at, failed, order}, nil
}

// pendingMetrics tells what each environment has that the next one lacks.
func (s *Server) pendingMetrics(ctx context.Context, now time.Time) ([]prometheus.Collector, error) {
	matrix, err := s.store.Matrix(ctx, nil, time.Time{}, store.AggScope{}, s.previews)
	if err != nil {
		return nil, err
	}
	changes := gauge("wtc_pending_changes", "Changes that run in one environment and not yet in the next.", "from", "to", "service")
	oldest := gauge("wtc_pending_oldest_timestamp_seconds", "Unix time when the oldest of them was merged.", "from", "to", "service")
	envs := query.Stages(matrix.Envs, s.configView.EnvOrder)
	for i := 1; i < len(envs); i++ {
		from, to := envs[i-1], envs[i]
		r, err := query.Pending(ctx, s.store, s.commits(ctx), query.PendingInput{From: from, To: to, Now: now, ChangesOnly: true, Migrations: s.migrations})
		if err != nil {
			return nil, err
		}
		for _, service := range r.Same {
			add(changes, 0, from, to, service)
		}
		for _, p := range r.Services {
			switch {
			case !p.Complete: // the changes aren't known, or it has never been there
			case p.Back: // the next one is ahead
				add(changes, 0, from, to, p.Service)
			case p.Total > 0:
				add(changes, float64(p.Total), from, to, p.Service)
				add(oldest, seconds(p.Oldest), from, to, p.Service)
			}
		}
	}
	return []prometheus.Collector{changes, oldest}, nil
}

func (s *Server) overdueMetrics(ctx context.Context, now time.Time) ([]prometheus.Collector, error) {
	r, err := s.overdue(ctx, now, store.AggScope{})
	if err != nil {
		return nil, err
	}
	items := gauge("wtc_overdue", "Things that should have happened by now, as wtc overdue lists them.", "check", "env", "service", "source")
	for _, check := range query.OverdueChecks {
		add(items, 0, check, "", "", "")
	}
	for _, i := range r.Items {
		add(items, 1, i.Check, i.Env, i.Service, i.Source)
	}
	return []prometheus.Collector{items}, nil
}

func (s *Server) doraMetrics(ctx context.Context, now time.Time) ([]prometheus.Collector, error) {
	r, err := query.DORA(ctx, s.store, s.commits(ctx), query.DORAInput{Since: now.Add(-doraPeriod), Until: now, Previews: s.previews, EnvOrder: s.configView.EnvOrder})
	if err != nil {
		return nil, err
	}
	deploys := gauge("wtc_dora_deployments", "Deploys of the last 30 days that brought another version.", "env")
	failures := gauge("wtc_dora_change_failure_ratio", "Share of them that failed, or that an alert or rollback followed within an hour.", "env")
	restore := gauge("wtc_dora_time_to_restore_seconds", "Average time that the alerts of the last 30 days fired.", "env")
	median := gauge("wtc_dora_lead_time_median_seconds", "Median time from a commit's push or build to its deploy, in the last 30 days.", "env")
	p90 := gauge("wtc_dora_lead_time_p90_seconds", "Time from a commit's push or build to its deploy that 9 of 10 stayed within, in the last 30 days.", "env")
	for _, g := range r.ByEnv {
		add(deploys, float64(g.Deploys), g.Key)
		if g.Deploys > 0 {
			add(failures, g.ChangeFailureRate, g.Key)
		}
		if g.MTTRSeconds != nil {
			add(restore, *g.MTTRSeconds, g.Key)
		}
	}
	for _, l := range r.LeadTime {
		if l.Samples > 0 {
			add(median, *l.MedianSeconds, l.Env)
			add(p90, *l.P90Seconds, l.Env)
		}
	}
	return []prometheus.Collector{deploys, failures, restore, median, p90}, nil
}

// doctorMetrics tells how well wtc is fed.
func (s *Server) doctorMetrics(ctx context.Context, now time.Time) ([]prometheus.Collector, error) {
	r, err := s.doctor(ctx, now)
	if err != nil {
		return nil, err
	}
	findings := gauge("wtc_doctor_findings", "What wtc doctor has to say, by check. For unmapped and clock_skew, the events of the last 24 hours.", "check")
	for check, n := range r.Findings() {
		add(findings, float64(n), check)
	}
	events := gauge("wtc_events", "Events in the ledger.")
	add(events, float64(r.TotalEvents))
	oldest := gauge("wtc_oldest_event_timestamp_seconds", "Unix time of the oldest event in the ledger.")
	if r.OldestEvent != nil {
		add(oldest, seconds(*r.OldestEvent))
	}
	last := gauge("wtc_last_event_timestamp_seconds", "Unix time of the latest event from each source, or of a repeat that wasn't stored.", "source")
	heard := map[string]time.Time{}
	for stream, at := range s.heard.all() {
		heard[stream.Source] = later(heard[stream.Source], at)
	}
	for _, h := range r.Sources {
		add(last, seconds(later(h.LastTS, heard[h.Source])), h.Source)
	}
	return []prometheus.Collector{findings, events, oldest, last}, nil
}

func later(a, b time.Time) time.Time {
	if a.Before(b) {
		return b
	}
	return a
}
