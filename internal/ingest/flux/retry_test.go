package flux

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// deliveries are the captured ones about a release, in the order of arrival.
func deliveries(t *testing.T, name string) []*Event {
	t.Helper()
	var all []*Event
	raw := loadFixture(t, "sequence_retries.json")
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(all, func(fe *Event) bool { return fe.InvolvedObject.Name != name })
}

func TestWhenAnAttemptBegan(t *testing.T) {
	for _, fe := range deliveries(t, "web") {
		if fe.Reason != "UpgradeFailed" {
			continue
		}
		ev, _, _ := Normalize(fe, testNow)
		at, whole := began(ev)
		if took := ev.TS.Sub(at); took < 13*time.Second || took > 16*time.Second || !whole {
			t.Errorf("%s: took %s, whole log %v; the timeout is 15s", ev.TS, took, whole)
		}
	}
	// An install's log is cut off, a template's error comes without any.
	mail, _, _ := Normalize(deliveries(t, "mail")[0], testNow)
	if at, whole := began(mail); at.IsZero() || whole {
		t.Errorf("began %s, whole %v", at, whole)
	}
	if at, whole := began(&model.Event{Payload: `{"message":"Helm install failed: no database given"}`}); !at.IsZero() || whole {
		t.Errorf("began %s, whole %v", at, whole)
	}
}

// What a Helm action adds to the entries about its release.
func TestRepeats(t *testing.T) {
	const (
		uninstalled = "UninstallSucceeded"
		remedied    = "Helm uninstall remediation for release shop/api.v1 with chart api@1.0.0 succeeded"
	)
	type entry struct{ action, ref, artifact, message string }
	one := func(e entry) *model.Event {
		status := model.StatusSucceeded
		if strings.HasSuffix(e.action, "Failed") {
			status = model.StatusFailed
		}
		return &model.Event{
			ID: e.action + e.ref, Ref: e.ref, Artifact: e.artifact, Status: status,
			DedupKey: "flux:prod:HelmRelease/shop/api:1.0.0:" + e.action + ":2026-12-26T10:00:00Z", Payload: mustPayload(map[string]any{"message": e.message}),
		}
	}
	const v1, v2 = "api@1.0.0", "api@2.0.0"
	for name, tt := range map[string]struct {
		before []entry // newest first
		now    entry
		want   string // the id of the entry, "" = news
	}{
		"nothing before":                 {nil, entry{"UpgradeFailed", "b", v1, "x"}, ""},
		"again":                          {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "x"}, "UpgradeFailedb"},
		"for another reason":             {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "y"}, "UpgradeFailedb"},
		"an install, tried as upgrade":   {[]entry{{"InstallFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "x"}, "InstallFailedb"},
		"another commit":                 {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "c", v1, "x"}, ""},
		"another chart":                  {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v2, "x"}, ""},
		"it works":                       {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeSucceeded", "b", v1, ""}, ""},
		"it had worked meanwhile":        {[]entry{{"UpgradeSucceeded", "b", v1, ""}, {"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "x"}, ""},
		"works twice":                    {[]entry{{"UpgradeSucceeded", "b", v1, ""}}, entry{"UpgradeSucceeded", "b", v1, ""}, ""},
		"rolled back in between":         {[]entry{{"RollbackSucceeded", "a", v1, ""}, {"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "x"}, "UpgradeFailedb"},
		"or that failed":                 {[]entry{{"RollbackFailed", "a", v1, "z"}, {"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "x"}, "UpgradeFailedb"},
		"uninstalled in between":         {[]entry{{uninstalled, "a", v1, remedied}, {"InstallFailed", "b", v1, "x"}}, entry{"InstallFailed", "b", v1, "x"}, "InstallFailedb"},
		"deleted in between":             {[]entry{{uninstalled, "a", v1, "Helm uninstall succeeded for release shop/api.v1"}, {"InstallFailed", "b", v1, "x"}}, entry{"InstallFailed", "b", v1, "x"}, ""},
		"changed by hand in between":     {[]entry{{"DriftDetected", "", "", ""}, {"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "b", v1, "x"}, "UpgradeFailedb"},
		"rolled back":                    {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"RollbackSucceeded", "a", v1, ""}, ""},
		"rolled back again":              {[]entry{{"RollbackSucceeded", "a", v1, ""}, {"UpgradeFailed", "b", v1, "x"}}, entry{"RollbackSucceeded", "a", v1, ""}, "RollbackSucceededa"},
		"rolled back from the next":      {[]entry{{"UpgradeFailed", "c", v1, "x"}, {"RollbackSucceeded", "a", v1, ""}, {"UpgradeFailed", "b", v1, "x"}}, entry{"RollbackSucceeded", "a", v1, ""}, ""},
		"the rollback fails this time":   {[]entry{{"RollbackSucceeded", "a", v1, ""}, {"UpgradeFailed", "b", v1, "x"}}, entry{"RollbackFailed", "a", v1, "z"}, ""},
		"tests fail after every upgrade": {[]entry{{"UpgradeSucceeded", "b", v1, ""}, {"RollbackSucceeded", "a", v1, ""}, {"TestFailed", "b", v1, "x"}}, entry{"TestFailed", "b", v1, "x"}, ""},
		"no commit is known":             {[]entry{{"UpgradeFailed", "", v1, "timeout after 5s"}}, entry{"UpgradeFailed", "", v1, "timeout after 7s"}, "UpgradeFailed"},
		"nor why":                        {[]entry{{"UpgradeFailed", "", v1, "x"}}, entry{"UpgradeFailed", "", v1, "y"}, ""},
		"it could be the next one":       {[]entry{{"UpgradeFailed", "b", v1, "x"}}, entry{"UpgradeFailed", "", v1, "x"}, ""},
		"rolled back, no commit known":   {[]entry{{"RollbackSucceeded", "", v1, ""}, {"UpgradeFailed", "", v1, "x"}}, entry{"RollbackSucceeded", "", v1, ""}, "RollbackSucceeded"},
	} {
		t.Run(name, func(t *testing.T) {
			var entries []model.Event
			for _, e := range tt.before {
				entries = append(entries, *one(e))
			}
			ev := one(tt.now)
			got := ""
			if e := (Report{Action: tt.now.action}).Repeats(ev, entries); e != nil {
				got = e.ID
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAddAttempt(t *testing.T) {
	at := func(min int) time.Time {
		return testNow.Add(time.Duration(min) * time.Minute).UTC().Truncate(time.Second)
	}
	attempt := func(min int, why string) *model.Event {
		return &model.Event{TS: at(min), Status: model.StatusFailed, Title: "HelmRelease shop/api: UpgradeFailed",
			Payload: mustPayload(map[string]any{"message": "Helm upgrade failed for release shop/api with chart api@1.0.0: " + why + "\n\nLast Helm logs:\n\n" + at(min).String()})}
	}
	e := attempt(0, "timeout")
	first := e.Payload
	check := func(what string, times int, last int, lastWhy string) {
		t.Helper()
		p := e.Attempts()
		if p.Times != times || !p.Last.Equal(at(last)) || !strings.Contains(p.LastMessage, lastWhy) || (lastWhy == "") != (p.LastMessage == "") {
			t.Errorf("%s: %+v", what, p)
		}
		if !e.TS.Equal(at(0)) || said(*e).Message != said(model.Event{Payload: first}).Message {
			t.Errorf("%s: it began earlier: %s, %s", what, e.TS, said(*e).Message)
		}
	}
	AddAttempt(e, attempt(2, "timeout"))
	check("again", 2, 2, "")
	if e.Title != "HelmRelease shop/api: UpgradeFailed, 2 times" {
		t.Error(e.Title)
	}
	AddAttempt(e, attempt(4, "no such secret, password=hunter2"))
	check("for another reason", 3, 4, "no such secret")
	if strings.Contains(e.Payload, "hunter2") {
		t.Errorf("not redacted: %s", e.Payload)
	}
	AddAttempt(e, attempt(3, "timeout"))
	check("reported late", 4, 4, "no such secret")
	AddAttempt(e, attempt(5, "timeout"))
	check("as at first", 5, 5, "")
	if e.Title != "HelmRelease shop/api: UpgradeFailed, 5 times" {
		t.Error(e.Title)
	}
}

// The second attempt was about commit c, which was reported after it.
func TestOvertook(t *testing.T) {
	first := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	entry := model.Event{
		ID: "1", TS: first, Ref: "bb", Env: "prod", Service: "api", Status: model.StatusFailed, Title: "HelmRelease shop/api: UpgradeFailed",
		DedupKey: "flux:prod:HelmRelease/shop/api:1.0.0+bb:UpgradeFailed:2026-12-26T10:00:00Z",
		Payload:  `{"message":"timeout","chart_commit":"bb","manifests_commit":"a"}`,
	}
	untouched := entry
	AddAttempt(&entry, &model.Event{TS: first.Add(time.Minute), Status: model.StatusFailed, Payload: `{"message":"no such secret"}`})
	r := &model.Release{Waiting: 1, Last: "bb"}
	a := &Applied{Ref: "c", At: first.Add(62 * time.Second)}

	b, c := a.Overtook(r, []model.Event{entry}, testNow)
	if b == nil || c == nil {
		t.Fatal("not noticed")
	}
	if b.Title != untouched.Title || b.Attempts().Times != 0 || !b.Attempts().Last.IsZero() || said(*b).Message != "timeout" || b.Ref != "bb" || !b.TS.Equal(first) {
		t.Errorf("the first: %+v", b)
	}
	if chart, manifests := c.ChartFromGit(); chart != "bb" || manifests != "c" || strings.Contains(c.Payload, "manifests_commit") {
		t.Errorf("its commits: %s, %s, %s", chart, manifests, c.Payload)
	}
	if c.ID == "1" || c.Ref != "c" || c.Title != untouched.Title || said(*c).Message != "no such secret" || c.Attempts().Times != 0 || c.Env != "prod" ||
		!c.TS.Equal(first.Add(time.Minute)) || c.DedupKey != "flux:prod:HelmRelease/shop/api:1.0.0+bb:UpgradeFailed:2026-12-26T10:01:00Z" {
		t.Errorf("the second: %+v", c)
	}
	if r.Waiting != 0 || r.Last != "c" {
		t.Errorf("c had its attempt: %+v", r)
	}

	if b, c := a.Overtook(r, nil, testNow); b != nil || c != nil {
		t.Error("nothing failed")
	}
}

// What is stored has no secrets in it, but what Flux sends can.
func TestARetryWithASecretInItsReason(t *testing.T) {
	failed := func(at time.Time) model.Event {
		return model.Event{
			TS: at, Status: model.StatusFailed, Title: "HelmRelease shop/api: UpgradeFailed",
			DedupKey: "flux:prod:HelmRelease/shop/api:1.0.0:UpgradeFailed:" + at.Format(time.RFC3339),
			Payload:  `{"message":"Helm upgrade failed for release shop/api with chart app@1.0.0: cannot connect with password=hunter2 to db"}`,
		}
	}
	first := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	entry, again := failed(first), failed(first.Add(time.Minute))
	entry.Payload = normalize.Redact(entry.Payload)

	report := Report{Action: "UpgradeFailed"}
	if report.Repeats(&again, []model.Event{entry}) == nil {
		t.Fatal("not taken for a retry")
	}
	AddAttempt(&entry, &again)
	if a := entry.Attempts(); a.Times != 2 || a.LastMessage != "" || strings.Contains(entry.Payload, "hunter2") {
		t.Errorf("%+v, %s", a, entry.Payload)
	}

	again.TS = first.Add(2 * time.Minute)
	again.Payload = `{"message":"no such secret, token=abcdef123456"}`
	AddAttempt(&entry, &again)
	if a := entry.Attempts(); a.LastMessage != "no such secret, token=[REDACTED]" {
		t.Errorf("%+v", a)
	}
}
