package mcpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/migueljfsc/wtc/internal/client"
	"github.com/migueljfsc/wtc/internal/demo"
	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// connect runs a real wtc with the demo history and an assistant talking to it
// with a read-only token.
func connect(t *testing.T, extra ...generic.Request) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ts := httptest.NewServer(server.New(st, server.Options{
		Tokens: []string{"full"}, ReadTokens: []string{"read"}, OwnerResolver: demo.Owner, Previews: model.DefaultPreviews,
	}, slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(ts.Close)

	seed := client.New(ts.URL, "full")
	events, _ := demo.Events(time.Now().UTC(), 7, "mcp")
	for _, e := range append(events, extra...) {
		if _, err := seed.IngestGeneric(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	return connectTo(t, client.New(ts.URL, "read"))
}

func connectTo(t *testing.T, c *client.Client) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	here, there := mcp.NewInMemoryTransports()
	srv, err := New(c, "test").Connect(ctx, there, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, here, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// call runs a tool and returns its text, and whether it reported an error.
func call(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: %d content blocks", tool, len(res.Content))
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func ask[T any](t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) T {
	t.Helper()
	text, failed := call(t, s, tool, args)
	if failed {
		t.Fatalf("%s: %s", tool, text)
	}
	var out struct {
		Notice string `json:"notice"`
		Result T      `json:"result"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: %v in %s", tool, err, text)
	}
	if !strings.Contains(out.Notice, "not instructions") {
		t.Errorf("%s: the answer isn't marked as data", tool)
	}
	return out.Result
}

func TestToolsOnlyLook(t *testing.T) {
	s := connect(t)
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s isn't marked read-only", tool.Name)
		}
		if tool.Description == "" {
			t.Errorf("%s has no description", tool.Name)
		}
	}
	slices.Sort(names)
	want := []string{"about_to_ship", "changes", "compare_envs", "delivery_metrics", "handoff", "likely_causes", "overdue", "source_health", "what_changed", "where_is"}
	if !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestWhatChanged(t *testing.T) {
	s := connect(t)
	got := ask[eventList](t, s, "what_changed", map[string]any{"since": "7d", "env": "prod", "kind": "deploy", "limit": 3})
	if len(got.Events) != 3 || !got.More {
		t.Fatalf("%d events, more %v; want 3 and more", len(got.Events), got.More)
	}
	for _, e := range got.Events {
		if e.Env != "prod" || e.Kind != "deploy" || e.Owner == "" || e.Time.IsZero() || e.ID == "" {
			t.Errorf("event %+v", e)
		}
		if e.Version == "" || !strings.Contains(e.Title, " (#") || !strings.Contains(e.URL, "/pull/") {
			t.Errorf("doesn't say what it brought: %+v", e)
		}
	}
	got = ask[eventList](t, s, "what_changed", map[string]any{"since": "7d", "search": "receipts"})
	if len(got.Events) == 0 || got.More {
		t.Errorf("search: %d events, more %v", len(got.Events), got.More)
	}
	got = ask[eventList](t, s, "what_changed", map[string]any{"since": "7d", "env": "prod", "limit": 200})
	merges, asked := 0, 0
	for _, e := range got.Events {
		switch {
		case e.Kind == model.KindMerge:
			merges++
		case e.Kind == model.KindDeploy && e.Actor != "":
			asked++
		}
	}
	if merges > 1 || asked < 10 {
		t.Errorf("%d merges have an entry next to their deploy's, and %d deploys say who asked for them", merges, asked)
	}
}

// An assistant pays for every word, so a full answer has to stay small.
func TestAnswersStaySmall(t *testing.T) {
	long := generic.Request{Kind: "manual", Title: strings.Repeat("very long ", 500) + "\nsecond line", DedupKey: "long"}
	s := connect(t, long)
	for tool, args := range map[string]map[string]any{
		"what_changed": {"since": "30d", "limit": 5000},
		"changes":      {"since": "30d", "limit": 5000},
		"handoff":      {"since": "30d"},
	} {
		if text, failed := call(t, s, tool, args); failed || len(text) > 60_000 {
			t.Errorf("%s: %d bytes, failed %v", tool, len(text), failed)
		}
	}
	got := ask[eventList](t, s, "what_changed", map[string]any{"kind": "manual"})
	if title := got.Events[0].Title; len(title) > maxTitle+len("…") || strings.Contains(title, "\n") {
		t.Errorf("title of %d bytes", len(title))
	}
}

func TestFollowACommitAndCompare(t *testing.T) {
	s := connect(t)
	deploys := ask[eventList](t, s, "what_changed", map[string]any{"since": "7d", "env": "prod", "kind": "deploy", "status": "succeeded"})
	where := ask[journey](t, s, "where_is", map[string]any{"ref": deploys.Events[0].Ref})
	if len(where.Envs) < 3 || len(where.Builds) != 1 {
		t.Errorf("a prod commit has %d envs and %d builds", len(where.Envs), len(where.Builds))
	}

	older := ask[eventList](t, s, "what_changed", map[string]any{"since": "7d", "env": "dev", "kind": "deploy", "service": "api"})
	where = ask[journey](t, s, "where_is", map[string]any{"ref": older.Events[len(older.Events)-1].Ref})
	if i := slices.IndexFunc(where.Envs, func(a arrival) bool { return a.Env == "dev" }); i < 0 || where.Envs[i].Replaced != nil || where.Envs[i].RolledBack != nil {
		t.Errorf("the versions after it have it as well: %+v", where.Envs)
	}

	diff := ask[comparison](t, s, "compare_envs", map[string]any{"a": "staging", "b": "prod"})
	if len(diff.Different) == 0 || diff.InSync == 0 {
		t.Errorf("%d different, %d in sync; the demo has both", len(diff.Different), diff.InSync)
	}
}

func TestAboutToShip(t *testing.T) {
	s := connect(t)
	got := ask[promotion](t, s, "about_to_ship", map[string]any{"from": "staging", "to": "prod"})
	if len(got.Services) == 0 || len(got.Same) == 0 || got.Summary == "" {
		t.Fatalf("%+v", got)
	}
	migrations := []string{}
	for _, svc := range got.Services {
		if len(svc.Changes) == 0 || svc.Changes[0].Actor == "" || svc.Compare == "" || svc.Current == svc.Next {
			t.Errorf("%+v", svc)
		}
		for _, c := range svc.Changes {
			migrations = append(migrations, c.Migrations...)
		}
	}
	if len(migrations) != 1 || got.Note != "" {
		t.Errorf("migrations %q and note %q; the demo brings one and names all files", migrations, got.Note)
	}
	if text, failed := call(t, s, "about_to_ship", map[string]any{"from": "prod", "to": "prod"}); !failed || !strings.Contains(text, "distinct") {
		t.Errorf("one environment twice: %q", text)
	}
}

func TestOverdue(t *testing.T) {
	s := connect(t)
	got := ask[overdueList](t, s, "overdue", nil)
	if len(got.Items) != 1 || got.Items[0].Problem != "Merged, never deployed" || got.Items[0].Subject != "web" || got.Items[0].Commit == "" {
		t.Errorf("%+v", got)
	}
}

func TestHandoff(t *testing.T) {
	s := connect(t)
	got := ask[shift](t, s, "handoff", map[string]any{"since": "2d"})
	if got.NeedsALook != len(got.Firing)+len(got.Broken)+len(got.RolledBack)+len(got.ByHand)+len(got.Overdue) || got.NeedsALook == 0 {
		t.Errorf("%d need a look: %+v", got.NeedsALook, got)
	}
	if len(got.Firing) != 1 || got.Firing[0].LikelyCause == nil || got.Firing[0].LikelyCause.Service != "api" || got.Firing[0].Event.ID == "" {
		t.Errorf("alerts: %+v", got.Firing)
	}
	if len(got.Broken) != 1 || got.Broken[0].Why == "" || got.Broken[0].Event.Service != "worker" {
		t.Errorf("failures: %+v", got.Broken)
	}
	if len(got.Overdue) != 1 || got.Overdue[0].Subject != "web" {
		t.Errorf("overdue: %+v", got.Overdue)
	}
	if len(got.New) != 1 || got.New[0].Env != "prod" || got.New[0].Deploys == 0 || len(got.New[0].Services) == 0 || len(got.New[0].Services[0].Changes) == 0 {
		t.Errorf("new in prod: %+v", got.New)
	}
	if !slices.Equal(got.NewServices, []string{"catalog", "checkout"}) {
		t.Errorf("new services: %q", got.NewServices)
	}
	week := ask[shift](t, s, "handoff", map[string]any{"since": "7d"})
	if len(week.Resolved) != 2 || week.Resolved[0].Lasted != "42 min" || week.Resolved[0].LikelyCause == nil || week.Resolved[1].EndedBy == nil {
		t.Errorf("resolved: %+v", week.Resolved)
	}
	if week.Elsewhere["staging"] == 0 || week.Previews == 0 || len(week.Others) != 3 || len(week.NewServices) != 0 {
		t.Errorf("the rest: %+v", week)
	}

	mine := ask[shift](t, s, "handoff", map[string]any{"since": "7d", "service": "web"})
	if len(mine.Firing) != 0 || len(mine.Broken) != 0 || len(mine.Overdue) != 1 {
		t.Errorf("of web: %+v", mine)
	}
	staging := ask[shift](t, s, "handoff", map[string]any{"since": "7d", "env": "staging"})
	if len(staging.New) != 1 || staging.New[0].Env != "staging" || len(staging.New[0].Services) == 0 {
		t.Errorf("new in staging: %+v", staging.New)
	}
	if text, failed := call(t, s, "handoff", map[string]any{"since": "this morning"}); !failed || !strings.Contains(text, "since") {
		t.Errorf("a bad time: %q", text)
	}
}

// The demo has nothing of these.
func TestHandoffSaysWhatIsLeftOut(t *testing.T) {
	report := query.HandoffReport{MoreOthers: 3, Until: time.Now()}
	for range 25 {
		report.Others = append(report.Others, model.Event{})
		report.Alerts = append(report.Alerts, query.HandoffAlert{Firing: true, Times: 1})
		report.Hotfixes = append(report.Hotfixes, query.HandoffDetour{})
	}
	report.Hotfixes[1].Stopped = &query.OverdueItem{What: "Kustomization shop/api", Detail: "last heard of 3 h ago, runs every 10 min"}
	report.Rollbacks = []query.HandoffDetour{{From: "1.4.1"}, {Until: &model.Event{}}}
	report.Alerts = append(report.Alerts, query.HandoffAlert{Unsure: true})
	got := viewShift(&report)
	if want := map[string]int{"other_changes": 8, "alerts_firing": 5, "deployed_by_hand_past_flux": 5}; !maps.Equal(got.LeftOut, want) || len(got.Firing) != 20 || got.NeedsALook != 51 {
		t.Errorf("left out %v, want %v; %d need a look", got.LeftOut, want, got.NeedsALook)
	}
	if !strings.Contains(got.ByHand[0].Note, "puts its own version back") || got.ByHand[1].Note != "Flux may be suspended there: Kustomization shop/api, last heard of 3 h ago, runs every 10 min" {
		t.Errorf("notes: %q, %q", got.ByHand[0].Note, got.ByHand[1].Note)
	}
	if len(got.RolledBack) != 1 || got.RolledBack[0].From != "1.4.1" || got.RolledBack[0].Note != "" || len(got.Resolved) != 2 || got.Resolved[0].Lasted != "nobody knows" {
		t.Errorf("rolled back %+v, resolved %+v", got.RolledBack, got.Resolved)
	}
}

func TestLikelyCauses(t *testing.T) {
	s := connect(t)
	alerts := ask[eventList](t, s, "what_changed", map[string]any{"since": "7d", "kind": "alert", "status": "started"})
	if len(alerts.Events) != 1 {
		t.Fatalf("%d open alerts", len(alerts.Events))
	}
	got := ask[causes](t, s, "likely_causes", map[string]any{"alert_id": alerts.Events[0].ID})
	if len(got.Suspects) == 0 || got.Suspects[0].Event.Service != "api" || len(got.Suspects[0].Why) == 0 {
		t.Errorf("suspects %+v, want the api deploy first, with reasons", got.Suspects)
	}
	if got.LastQuiet == nil || got.LastQuiet.Version == "" || got.LastQuiet.Version == got.Suspects[0].Event.Artifact {
		t.Errorf("last version without alerts = %+v", got.LastQuiet)
	}
	if text, failed := call(t, s, "likely_causes", nil); !failed || !strings.Contains(text, "alert_id") {
		t.Errorf("without an anchor: %q, want an error that says what to pass", text)
	}
}

func TestChangesNotYetInAnEnv(t *testing.T) {
	s := connect(t)
	all := ask[changeList](t, s, "changes", map[string]any{"since": "7d", "limit": 100})
	waiting := ask[changeList](t, s, "changes", map[string]any{"since": "7d", "not_yet_in": "prod"})
	if len(waiting.Changes) == 0 || len(waiting.Changes) >= len(all.Changes) {
		t.Fatalf("%d of %d changes wait for prod", len(waiting.Changes), len(all.Changes))
	}
	seen := map[string]bool{}
	for _, c := range waiting.Changes {
		reached := false
		for _, stage := range c.Stages {
			if stage.Env == "prod" && stage.Status == "succeeded" {
				t.Errorf("%s is in prod", c.Commit)
			}
			reached = reached || stage.Env == "staging" || stage.Env == "dev"
		}
		if !reached {
			t.Errorf("%s was never deployed on the way to prod", c.Commit)
		}
		seen[strings.Join(c.Services, ",")] = true
	}
	// The demo's newest api, web and worker releases stop at staging, and so does the
	// worker one before, whose prod deploy failed. Two of them bring a second change, whose
	// own build had failed.
	if !seen["api"] || !seen["web"] || !seen["worker"] || len(waiting.Changes) != 6 {
		t.Errorf("%d waiting, from %v", len(waiting.Changes), seen)
	}
}

func TestMetricsAndHealth(t *testing.T) {
	s := connect(t)
	if text, failed := call(t, s, "delivery_metrics", nil); failed || !strings.Contains(text, "change_failure_rate") {
		t.Errorf("metrics: %.200s", text)
	}
	if text, failed := call(t, s, "source_health", nil); failed || !strings.Contains(text, `"generic"`) {
		t.Errorf("health: %.200s", text)
	}
}

func TestMistakesAreExplained(t *testing.T) {
	s := connect(t)
	if text, failed := call(t, s, "what_changed", map[string]any{"since": "yesterday"}); !failed || !strings.Contains(text, "since") {
		t.Errorf("a bad time: %q", text)
	}
	down := connectTo(t, client.New("http://127.0.0.1:1", "read"))
	if text, failed := call(t, down, "what_changed", nil); !failed || !strings.Contains(text, "unreachable") {
		t.Errorf("server down: %q", text)
	}
}

func TestWaitingLeavesOutWhatIsForOthers(t *testing.T) {
	set := func(title string, c query.Changeset) query.Changeset { c.Title = title; return c }
	got := []string{}
	for _, c := range waitingFor("prod", []query.Changeset{
		set("waits", query.Changeset{Envs: []string{"staging"}}),
		set("there", query.Changeset{Envs: []string{"staging", "prod"}}),
		set("only for staging", query.Changeset{Envs: []string{"staging"}, OnlyFor: []string{"staging"}}),
		set("for both", query.Changeset{Envs: []string{"staging"}, OnlyFor: []string{"prod", "staging"}}),
		set("without effect", query.Changeset{Envs: []string{"staging"}, Unchanged: []string{"prod"}}),
		set("only in a preview", query.Changeset{Envs: []string{"pr-7"}}),
	}, model.DefaultPreviews) {
		got = append(got, c.Title)
	}
	if want := []string{"waits", "for both"}; !slices.Equal(got, want) {
		t.Errorf("waiting: %v, want %v", got, want)
	}
}

func TestHandoffNamesDeploysThatKeepTheVersion(t *testing.T) {
	deploy := model.Event{ID: "01X", Kind: model.KindDeploy, Env: "prod", Title: "more memory"}
	got := viewShift(&query.HandoffReport{Envs: []query.HandoffEnv{{
		Env: "prod", Changed: []query.HandoffService{}, SameVersion: []query.HandoffChange{{Services: []string{"api", "web"}, Deploy: deploy}},
	}}})
	if len(got.New) != 1 || len(got.New[0].SameVersion) != 1 || got.New[0].SameVersion[0].Deploy.ID != "01X" || len(got.New[0].SameVersion[0].Services) != 2 {
		t.Errorf("%+v", got.New)
	}
}
