package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/migueljfsc/wtc/internal/ingest/mapping"
	"github.com/migueljfsc/wtc/internal/ingest/poll"
	"github.com/migueljfsc/wtc/internal/metrics"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

type metricsLab struct {
	t   *testing.T
	st  *store.Store
	now time.Time
	n   int
}

func newMetricsLab(t *testing.T) *metricsLab {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &metricsLab{t: t, st: st, now: time.Now().UTC().Truncate(time.Second)}
}

func (l *metricsLab) put(kind model.Kind, env, service string, ago time.Duration, edit ...func(*model.Event)) {
	l.t.Helper()
	l.n++
	e := model.Event{
		ID: model.NewID(), TS: l.now.Add(-ago), IngestedAt: l.now, Source: model.SourceGeneric, Kind: kind, Status: model.StatusSucceeded,
		Env: env, Service: service, Title: "something", DedupKey: fmt.Sprintf("lab:%d", l.n),
	}
	for _, f := range edit {
		f(&e)
	}
	if _, _, err := l.st.Ingest(context.Background(), &e); err != nil {
		l.t.Fatal(err)
	}
}

func (l *metricsLab) server(opts Options) *Server {
	return New(l.st, opts, slog.New(slog.DiscardHandler))
}

// scrape returns the lines about metrics whose names begin with one of the prefixes.
func scrape(t *testing.T, s *Server, prefixes ...string) []string {
	t.Helper()
	w := httptest.NewRecorder()
	s.Metrics().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("scrape = %d: %s", w.Code, w.Body)
	}
	body, _ := io.ReadAll(w.Body)
	var out []string
	for line := range strings.Lines(string(body)) {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(line, p) }) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func expectLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func failed(e *model.Event)   { e.Status = model.StatusFailed }
func started(e *model.Event)  { e.Status = model.StatusStarted }
func degraded(e *model.Event) { e.Status = model.StatusDegraded }

func image(tag string) func(*model.Event) {
	return func(e *model.Event) { e.Artifact = "ghcr.io/acme/" + e.Service + ":" + tag }
}

func cluster(name string) func(*model.Event) { return func(e *model.Event) { e.Cluster = name } }

func (l *metricsLab) unix(ago time.Duration) string {
	return fmt.Sprintf("%g", float64(l.now.Add(-ago).Unix())) // as the exposition format has it
}

func TestDeploymentMetrics(t *testing.T) {
	l := newMetricsLab(t)
	l.put(model.KindDeploy, "prod", "api", 3*time.Hour, image("1.0"))
	l.put(model.KindDeploy, "prod", "api", 2*time.Hour, image("1.1"), failed)
	l.put(model.KindDeploy, "prod", "api", 1*time.Hour, image("1.2"), started)
	l.put(model.KindDeploy, "prod", "web", 4*time.Hour, image("7"), degraded)
	l.put(model.KindDeploy, "prod", "web", 3*time.Hour, image("8"))
	l.put(model.KindDeploy, "prod", "web", 1*time.Hour, image("9"), started)
	l.put(model.KindDeploy, "prod", "edge", 3*time.Hour, image("1"), cluster("eu"))
	l.put(model.KindDeploy, "prod", "edge", 2*time.Hour, image("2"), cluster("us"))
	l.put(model.KindDeploy, "prod", "edge", 1*time.Hour, image("2"), cluster("ap"))
	l.put(model.KindDeploy, "prod", "back", 3*time.Hour, image("2"), failed)
	l.put(model.KindRollback, "prod", "back", 2*time.Hour, image("1"))
	l.put(model.KindDeploy, "prod", "never", 3*time.Hour, image("1"), degraded, cluster("eu"))
	l.put(model.KindDeploy, "prod", "never", 3*time.Hour, image("1"), failed, cluster("us"))
	l.put(model.KindDeploy, "prod", "stays", 3*time.Hour, image("5"))
	l.put(model.KindRemoval, "prod", "stays", 1*time.Hour, failed)
	// Somebody recorded these by hand, without the name of the cluster.
	l.put(model.KindDeploy, "prod", "hand", 5*time.Hour, image("1"), failed)
	l.put(model.KindDeploy, "prod", "hand", 4*time.Hour, image("2"), cluster("eu"))
	l.put(model.KindDeploy, "prod", "hand", 3*time.Hour, image("3"))
	l.put(model.KindDeploy, "prod", "older", 5*time.Hour, image("1"))
	l.put(model.KindDeploy, "prod", "older", 4*time.Hour, image("2"), cluster("eu"))
	l.put(model.KindDeploy, "prod", "older", 3*time.Hour, image("3"), cluster("us"))
	l.put(model.KindDeploy, "prod", "newer", 5*time.Hour, image("1"), cluster("eu"))
	l.put(model.KindDeploy, "prod", "newer", 4*time.Hour, image("2"), cluster("us"))
	l.put(model.KindDeploy, "prod", "newer", 3*time.Hour, image("3"))
	l.put(model.KindDeploy, "prod", "gone", 3*time.Hour, image("1"))
	l.put(model.KindDeploy, "prod", "gone", 2*time.Hour, image("2"), failed)
	l.put(model.KindRemoval, "prod", "gone", 1*time.Hour)
	l.put(model.KindDeploy, "prod", "slip", 5*time.Hour, image("1"), failed)
	l.put(model.KindDeploy, "prod", "slip", 4*time.Hour, image("1"), cluster("eu"))
	l.put(model.KindDeploy, "prod", "fixed", 5*time.Hour, image("1"), cluster("eu"), failed)
	l.put(model.KindDeploy, "prod", "fixed", 4*time.Hour, image("2"))
	l.put(model.KindDeploy, "pr-12", "api", 1*time.Hour, image("x"))
	l.put(model.KindDeploy, "pr-12", "web", 1*time.Hour, image("x"), failed)

	expectLines(t, scrape(t, l.server(Options{Previews: model.DefaultPreviews}), "wtc_deployment_"),
		`wtc_deployment_info{env="prod",service="api",version="1.0"} 1`,
		`wtc_deployment_info{env="prod",service="web",version="8"} 1`,
		`wtc_deployment_info{env="prod",service="back",version="1"} 1`,
		`wtc_deployment_info{env="prod",service="edge",version="1"} 1`,
		`wtc_deployment_info{env="prod",service="edge",version="2"} 1`,
		`wtc_deployment_timestamp_seconds{env="prod",service="api"} `+l.unix(3*time.Hour),
		`wtc_deployment_timestamp_seconds{env="prod",service="web"} `+l.unix(3*time.Hour),
		`wtc_deployment_timestamp_seconds{env="prod",service="back"} `+l.unix(2*time.Hour),
		`wtc_deployment_timestamp_seconds{env="prod",service="edge"} `+l.unix(1*time.Hour),
		`wtc_deployment_failed{env="prod",service="api"} 1`,
		`wtc_deployment_failed{env="prod",service="web"} 0`,
		`wtc_deployment_failed{env="prod",service="back"} 0`,
		`wtc_deployment_failed{env="prod",service="edge"} 0`,
		`wtc_deployment_failed{env="prod",service="never"} 1`,
		`wtc_deployment_info{env="prod",service="stays",version="5"} 1`,
		`wtc_deployment_info{env="prod",service="hand",version="3"} 1`,
		`wtc_deployment_timestamp_seconds{env="prod",service="hand"} `+l.unix(3*time.Hour),
		`wtc_deployment_failed{env="prod",service="hand"} 0`,
		`wtc_deployment_info{env="prod",service="older",version="2"} 1`,
		`wtc_deployment_info{env="prod",service="older",version="3"} 1`,
		`wtc_deployment_timestamp_seconds{env="prod",service="older"} `+l.unix(3*time.Hour),
		`wtc_deployment_failed{env="prod",service="older"} 0`,
		`wtc_deployment_info{env="prod",service="newer",version="1"} 1`,
		`wtc_deployment_info{env="prod",service="newer",version="2"} 1`,
		`wtc_deployment_info{env="prod",service="newer",version="3"} 1`,
		`wtc_deployment_timestamp_seconds{env="prod",service="newer"} `+l.unix(3*time.Hour),
		`wtc_deployment_failed{env="prod",service="newer"} 0`,
		`wtc_deployment_info{env="prod",service="slip",version="1"} 1`,
		`wtc_deployment_timestamp_seconds{env="prod",service="slip"} `+l.unix(4*time.Hour),
		`wtc_deployment_failed{env="prod",service="slip"} 0`,
		`wtc_deployment_info{env="prod",service="fixed",version="2"} 1`,
		`wtc_deployment_timestamp_seconds{env="prod",service="fixed"} `+l.unix(4*time.Hour),
		`wtc_deployment_failed{env="prod",service="fixed"} 0`,
		`wtc_deployment_timestamp_seconds{env="prod",service="stays"} `+l.unix(3*time.Hour),
		`wtc_deployment_failed{env="prod",service="stays"} 0`,
	)
}

func TestEnvironmentOrder(t *testing.T) {
	l := newMetricsLab(t)
	for _, env := range []string{"tools", "live", "ci", "test", "acc", "pr-7"} {
		l.put(model.KindDeploy, env, "api", time.Hour, image("1"))
	}
	s := l.server(Options{Previews: model.DefaultPreviews})
	s.configView.EnvOrder = []string{"test", "acc", "live"}
	expectLines(t, scrape(t, s, "wtc_environment_order"),
		`wtc_environment_order{env="test"} 1`,
		`wtc_environment_order{env="acc"} 2`,
		`wtc_environment_order{env="live"} 3`,
		`wtc_environment_order{env="ci"} 4`, // have no place in the order
		`wtc_environment_order{env="tools"} 5`,
	)
}

func TestPendingMetrics(t *testing.T) {
	l := newMetricsLab(t)
	sha := func(n int) string { return strings.Repeat(fmt.Sprintf("%x", n), 40) }
	merge := func(service string, n int, ago time.Duration) {
		l.put(model.KindMerge, "", service, ago, func(e *model.Event) {
			e.Repo, e.Ref, e.Title = "acme/"+service, sha(n), fmt.Sprintf("PR #%d merged: change", n)
		})
	}
	for n := 1; n <= 4; n++ {
		merge("api", n, time.Duration(10-n)*time.Hour)
	}
	merge("web", 5, 7*time.Hour)
	merge("web", 6, 6*time.Hour)
	merge("web", 8, 5*time.Hour)
	tag := func(n int) func(*model.Event) { return image("sha-" + sha(n)[:7]) }
	l.put(model.KindDeploy, "live", "api", 5*time.Hour, tag(1))
	l.put(model.KindDeploy, "test", "api", 4*time.Hour, tag(4)) // 2, 3 and 4 wait
	l.put(model.KindDeploy, "test", "web", 4*time.Hour, tag(6))
	l.put(model.KindDeploy, "live", "web", 3*time.Hour, tag(8)) // live is ahead
	l.put(model.KindDeploy, "live", "same", 5*time.Hour, tag(1))
	l.put(model.KindDeploy, "test", "same", 5*time.Hour, tag(1))
	l.put(model.KindDeploy, "live", "odd", 5*time.Hour, image("blue"))
	l.put(model.KindDeploy, "test", "odd", 5*time.Hour, image("green")) // nobody knows
	merge("new", 10, 6*time.Hour)
	l.put(model.KindDeploy, "live", "new", 5*time.Hour, tag(7)) // a commit from before wtc, or of another repo
	l.put(model.KindDeploy, "test", "new", 5*time.Hour, tag(10))
	merge("lab", 9, 6*time.Hour)
	l.put(model.KindDeploy, "test", "lab", 5*time.Hour, tag(9))  // only there
	l.put(model.KindDeploy, "other", "api", 5*time.Hour, tag(1)) // has no place in the order

	s := l.server(Options{})
	s.configView.EnvOrder = []string{"test", "live"}
	expectLines(t, scrape(t, s, "wtc_pending_"),
		`wtc_pending_changes{from="test",service="api",to="live"} 3`,
		`wtc_pending_changes{from="test",service="same",to="live"} 0`,
		`wtc_pending_changes{from="test",service="web",to="live"} 0`,
		`wtc_pending_oldest_timestamp_seconds{from="test",service="api",to="live"} `+l.unix(8*time.Hour),
	)
}

func TestLeadTimeMetrics(t *testing.T) {
	l := newMetricsLab(t)
	for n, took := range []time.Duration{time.Hour, 2 * time.Hour, 11 * time.Hour} {
		sha := strings.Repeat(fmt.Sprint(n+1), 40)
		l.put(model.KindBuild, "", "api", 48*time.Hour, func(e *model.Event) { e.Repo, e.Ref = "acme/api", sha })
		l.put(model.KindDeploy, "prod", "api", 48*time.Hour-took, image("sha-"+sha[:7]))
	}
	expectLines(t, scrape(t, l.server(Options{}), "wtc_dora_lead"),
		`wtc_dora_lead_time_median_seconds{env="prod"} 7200`,
		`wtc_dora_lead_time_p90_seconds{env="prod"} 33120`,
	)
}

func TestSourceMetrics(t *testing.T) {
	l := newMetricsLab(t)
	polls := poll.NewStatus()
	polls.Swept("github", 90*time.Second, []poll.Failure{{Repo: "acme/api", Err: errors.New("not found")}}, l.now)
	polls.Swept("gitlab", time.Minute, nil, l.now)
	flux := func(e *model.Event) { e.Source = model.SourceFlux }
	l.put(model.KindDeploy, "prod", "api", 3*time.Hour, flux)
	l.put(model.KindMerge, "", "api", 2*time.Hour, func(e *model.Event) { e.Source = model.SourceGitHub })
	s := l.server(Options{Polls: polls})
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC) // later than what is stored
	s.heard.last = map[query.Stream]time.Time{{Source: "flux", Cluster: "eu"}: at, {Source: "flux", Cluster: "us"}: at.Add(-time.Hour)}

	expectLines(t, scrape(t, s, "wtc_poll_failing", "wtc_poll_interval", "wtc_last_event"),
		`wtc_poll_failing_repos{source="github"} 1`,
		`wtc_poll_failing_repos{source="gitlab"} 0`,
		`wtc_poll_interval_seconds{source="github"} 90`,
		`wtc_poll_interval_seconds{source="gitlab"} 60`,
		`wtc_last_event_timestamp_seconds{source="github"} `+l.unix(2*time.Hour),
		fmt.Sprintf(`wtc_last_event_timestamp_seconds{source="flux"} %g`, float64(at.Unix())),
	)
}

func TestRetentionMetrics(t *testing.T) {
	l := newMetricsLab(t)
	l.put(model.KindDeploy, "prod", "api", 50*time.Hour)
	l.put(model.KindDeploy, "pr-1", "api", 50*time.Hour)
	l.put(model.KindDeploy, "prod", "api", time.Hour)
	l.put(model.KindDeploy, "prod", "web", 50*time.Hour) // still runs
	before := testutil.ToFloat64(metrics.RetentionDeleted)
	metrics.RetentionLastSuccess.Set(0)
	r := NewRetentionScheduler(l.st, 40*time.Hour, 30*time.Hour, time.Hour, model.DefaultPreviews, slog.New(slog.DiscardHandler))
	r.prune(t.Context())
	if n := testutil.ToFloat64(metrics.RetentionDeleted) - before; n != 2 {
		t.Errorf("deleted %v, want 2", n)
	}
	if at := testutil.ToFloat64(metrics.RetentionLastSuccess); at < float64(l.now.Unix()) {
		t.Errorf("last success at %v", at)
	}
}

func TestReportMetrics(t *testing.T) {
	l := newMetricsLab(t)
	l.put(model.KindDeploy, "prod", "api", 50*time.Hour, image("1"))
	l.put(model.KindDeploy, "prod", "api", 40*time.Hour, image("2"), failed)
	l.put(model.KindDeploy, "prod", "api", 30*time.Hour, image("3"), started)
	l.put(model.KindDeploy, "", "api", 2*time.Hour, image("3"))
	resolved := func(e *model.Event) {
		ms := int64(90_000)
		e.DurationMS = &ms
	}
	l.put(model.KindAlert, "prod", "api", 20*time.Hour, resolved)
	l.put(model.KindAlert, "dev", "api", 20*time.Hour, resolved) // where nothing was deployed

	got := scrape(t, l.server(Options{}), "wtc_overdue", "wtc_dora", "wtc_doctor", "wtc_events", "wtc_oldest", "wtc_last_event", "wtc_report_success")
	expectLines(t, got,
		`wtc_overdue{check="blocked",env="",service="",source=""} 0`,
		`wtc_overdue{check="not_deployed",env="",service="",source=""} 0`,
		`wtc_overdue{check="not_fetched",env="",service="",source=""} 0`,
		`wtc_overdue{check="not_updated",env="",service="",source=""} 0`,
		`wtc_overdue{check="not_finished",env="",service="",source=""} 0`,
		`wtc_overdue{check="not_finished",env="prod",service="api",source="generic"} 1`,
		`wtc_overdue{check="quiet",env="",service="",source=""} 0`,
		`wtc_overdue{check="stopped",env="",service="",source=""} 0`,
		`wtc_overdue{check="waiting",env="",service="",source=""} 0`,
		`wtc_dora_deployments{env="dev"} 0`,
		`wtc_dora_time_to_restore_seconds{env="dev"} 90`,
		`wtc_dora_deployments{env="prod"} 2`,
		`wtc_dora_change_failure_ratio{env="prod"} 0.5`,
		`wtc_dora_time_to_restore_seconds{env="prod"} 90`,
		`wtc_doctor_findings{check="aliases"} 0`,
		`wtc_doctor_findings{check="clock_skew"} 0`,
		`wtc_doctor_findings{check="conflicts"} 0`,
		`wtc_doctor_findings{check="incomplete"} 0`,
		`wtc_doctor_findings{check="poll_failures"} 0`,
		`wtc_doctor_findings{check="refused"} 0`,
		`wtc_doctor_findings{check="unheard"} 0`,
		`wtc_doctor_findings{check="unmapped"} 1`,
		`wtc_doctor_findings{check="unowned_services"} 0`,
		`wtc_doctor_findings{check="waiting"} 0`,
		`wtc_doctor_findings{check="webhook_churn"} 0`,
		`wtc_doctor_findings{check="webhook_mapping_errors"} 0`,
		`wtc_events 6`,
		`wtc_oldest_event_timestamp_seconds `+l.unix(50*time.Hour),
		`wtc_last_event_timestamp_seconds{source="generic"} `+l.unix(2*time.Hour),
		`wtc_report_success{report="deployments"} 1`,
		`wtc_report_success{report="doctor"} 1`,
		`wtc_report_success{report="dora"} 1`,
		`wtc_report_success{report="overdue"} 1`,
		`wtc_report_success{report="pending"} 1`,
	)
}

// TestCountChanges looks at one service of its own, since the counters are shared by all
// tests.
func TestCountChanges(t *testing.T) {
	metrics.Changes.Reset() // go test -count
	metrics.ChangeDuration.Reset()
	l := newMetricsLab(t)
	l.put(model.KindDeploy, "prod", "counted", 40*time.Hour)
	l.put(model.KindDeploy, "prod", "counted-old", flowsWindow+time.Hour)
	l.put(model.KindMerge, "", "counted", 40*time.Hour)
	l.put(model.KindConfigChange, "prod", "counted", 40*time.Hour)
	l.put(model.KindAlert, "prod", "counted", 40*time.Hour)
	s := l.server(Options{Previews: model.DefaultPreviews})

	// The series are there before anything happens.
	expectLines(t, scrape(t, s, `wtc_changes_total{env="prod",kind="deploy",service="counted`, `wtc_changes_total{env="",kind="merge",service="counted`, `wtc_changes_total{env="prod",kind="config`),
		`wtc_changes_total{env="prod",kind="deploy",service="counted",status="succeeded"} 0`,
		`wtc_changes_total{env="prod",kind="deploy",service="counted",status="failed"} 0`,
		`wtc_changes_total{env="prod",kind="deploy",service="counted",status="degraded"} 0`,
		`wtc_changes_total{env="prod",kind="config_change",service="counted",status="succeeded"} 0`,
		`wtc_changes_total{env="prod",kind="config_change",service="counted",status="failed"} 0`,
		`wtc_changes_total{env="",kind="merge",service="counted",status="succeeded"} 0`,
	)

	run := func(status model.Status, ms int64) func(*model.Event) {
		return func(e *model.Event) {
			e.DedupKey, e.Status = "counted:run", status
			if ms > 0 {
				e.DurationMS = &ms
			}
		}
	}
	l.put(model.KindDeploy, "prod", "counted", time.Minute, run(model.StatusStarted, 0))
	l.put(model.KindDeploy, "prod", "counted", time.Minute, run(model.StatusSucceeded, 42_000))
	l.put(model.KindDeploy, "prod", "counted", time.Minute, run(model.StatusSucceeded, 42_000)) // delivered again
	l.put(model.KindDeploy, "prod", "counted", time.Minute, failed, func(e *model.Event) { ms := int64(7000); e.DurationMS = &ms })
	l.put(model.KindDeploy, "prod", "counted", countedWithin+time.Hour) // a poller reads history
	l.put(model.KindReconcile, "prod", "counted", time.Minute)
	l.put(model.KindAlert, "prod", "counted", time.Minute)
	l.put(model.KindDeploy, "pr-1", "counted", time.Minute)
	l.put(model.KindDeploy, "pr-2", "counted", time.Minute)

	got := slices.DeleteFunc(scrape(t, s, "wtc_changes_total", "wtc_change_duration"), func(line string) bool {
		return !strings.Contains(line, `service="counted"`) || strings.Contains(line, `kind="merge"`) || strings.Contains(line, `kind="config_change"`)
	})
	expectLines(t, got,
		`wtc_changes_total{env="prod",kind="deploy",service="counted",status="succeeded"} 1`,
		`wtc_changes_total{env="prod",kind="deploy",service="counted",status="failed"} 1`,
		`wtc_changes_total{env="prod",kind="deploy",service="counted",status="degraded"} 0`,
		`wtc_changes_total{env="preview",kind="deploy",service="counted",status="degraded"} 0`,
		`wtc_changes_total{env="preview",kind="deploy",service="counted",status="succeeded"} 2`,
		`wtc_changes_total{env="preview",kind="deploy",service="counted",status="failed"} 0`,
		`wtc_change_duration_seconds_sum{env="prod",kind="deploy",service="counted"} 42`,
		`wtc_change_duration_seconds_count{env="prod",kind="deploy",service="counted"} 1`,
	)
}

func TestCountersBeginAtZero(t *testing.T) {
	for _, c := range []*prometheus.CounterVec{metrics.Ingested, metrics.Refused, metrics.MappingErrors, metrics.Suppressed, metrics.Filtered} {
		c.Reset() // other tests have used them
	}
	s := newMetricsLab(t).server(Options{Mappers: map[string]*mapping.Mapper{"jenkins": nil}})
	var want []string
	for name, sources := range map[string]string{
		"wtc_ingested_total":       "github gitlab flux argocd helm kubectl terraform manual generic alertmanager jenkins",
		"wtc_refused_total":        "github gitlab flux argocd generic alertmanager jenkins",
		"wtc_suppressed_total":     "flux argocd",
		"wtc_filtered_total":       "flux argocd",
		"wtc_mapping_errors_total": "jenkins",
	} {
		for _, source := range strings.Fields(sources) {
			want = append(want, fmt.Sprintf(`%s{source=%q} 0`, name, source))
		}
	}
	expectLines(t, scrape(t, s, "wtc_ingested", "wtc_refused", "wtc_suppressed", "wtc_filtered", "wtc_mapping_errors"), want...)
}

func TestCountRefused(t *testing.T) {
	ts := newTestServer(t)
	before := testutil.ToFloat64(metrics.Refused.WithLabelValues("github"))
	if resp, _ := doRequest(t, http.MethodPost, ts.URL+"/ingest/github", "", []byte(`{}`)); resp.StatusCode < 400 {
		t.Fatalf("unsigned delivery = %d", resp.StatusCode)
	}
	if got := testutil.ToFloat64(metrics.Refused.WithLabelValues("github")) - before; got != 1 {
		t.Errorf("wtc_refused_total moved by %v, want 1", got)
	}
}

// numbersOf collects the values of one gauge.
func numbersOf(r *reports, name string) []string {
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(r)
	families, _ := reg.Gather()
	var out []string
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, m := range f.GetMetric() {
			label := ""
			if len(m.GetLabel()) > 0 {
				label = m.GetLabel()[0].GetValue() + "="
			}
			out = append(out, fmt.Sprint(label, m.GetGauge().GetValue()))
		}
	}
	return out
}

func TestReportsPace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reads, takes := 0, time.Second
		var failure error
		broken := false
		var logged []string
		r := &reports{
			running: t.Context(),
			log:     func(name string, err error) { logged = append(logged, name+": "+err.Error()) },
			of: []report{
				{"count", func(context.Context, time.Time) ([]prometheus.Collector, error) {
					time.Sleep(takes)
					reads++
					n := gauge("reads", "")
					add(n, float64(reads))
					return []prometheus.Collector{n}, nil
				}},
				{"other", func(context.Context, time.Time) ([]prometheus.Collector, error) {
					if broken {
						panic("out of range")
					}
					return []prometheus.Collector{gauge("other", "")}, failure
				}},
			},
		}
		expect := func(when string, want ...string) {
			t.Helper()
			if got := numbersOf(r, "reads"); !slices.Equal(got, want) {
				t.Errorf("%s: %v, want %v", when, got, want)
			}
		}
		expect("at first", "1")
		time.Sleep(30 * time.Second)
		expect("within a minute", "1")
		time.Sleep(31 * time.Second)
		expect("after a minute", "2")

		// A slow ledger doesn't hold up the scrape, and isn't asked as often.
		takes = 9 * time.Second
		time.Sleep(time.Minute)
		start := time.Now()
		expect("while it reads", "2")
		if took := time.Since(start); took != reportsWait {
			t.Errorf("the scrape took %s", took)
		}
		expect("while it still reads", "3")
		time.Sleep(170 * time.Second)
		start = time.Now()
		expect("before 20 times that is over", "3")
		if took := time.Since(start); took != 0 {
			t.Errorf("the scrape took %s, so it read again", took)
		}
		time.Sleep(2 * time.Second)
		start = time.Now()
		expect("after it", "3")
		if took := time.Since(start); took != reportsWait {
			t.Errorf("the scrape took %s, so it read nothing", took)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()

		// A part that fails takes nothing else with it.
		takes, failure = 0, errors.New("no such table")
		time.Sleep(time.Hour)
		if got := numbersOf(r, "wtc_report_success"); !slices.Equal(got, []string{"count=1", "other=0"}) {
			t.Errorf("success: %v", got)
		}
		expect("next to a failure", "5")
		if !slices.Equal(logged, []string{"other: no such table"}) {
			t.Errorf("logged %q", logged)
		}

		// Neither does a mistake in our code.
		failure, broken = nil, true
		time.Sleep(time.Hour)
		if got := numbersOf(r, "wtc_report_success"); !slices.Equal(got, []string{"count=1", "other=0"}) {
			t.Errorf("success after a panic: %v", got)
		}
		if len(logged) != 2 || !strings.HasPrefix(logged[1], "other: panic: out of range\n") {
			t.Errorf("logged %q", logged)
		}
	})
}

func TestMetricNames(t *testing.T) {
	l := newMetricsLab(t)
	sha := strings.Repeat("ab12", 10)
	l.put(model.KindBuild, "", "api", 2*time.Hour, func(e *model.Event) { e.Repo, e.Ref = "acme/api", sha })
	l.put(model.KindDeploy, "prod", "api", time.Hour, image("sha-"+sha[:7]))
	l.put(model.KindAlert, "prod", "api", time.Minute, func(e *model.Event) { ms := int64(1000); e.DurationMS = &ms })
	own := prometheus.NewRegistry()
	s := l.server(Options{Version: "1.2.3"})
	own.MustRegister(&reports{of: s.reports(), log: s.logReport, running: s.running})
	problems, err := testutil.GatherAndLint(own)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("%s: %s", p.Metric, p.Text)
	}
	if got := scrape(t, s, "wtc_build_info"); len(got) != 1 || !strings.Contains(got[0], `version="1.2.3"`) {
		t.Errorf("build info: %q", got)
	}
}
