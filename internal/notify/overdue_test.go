package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
)

var lateItem = query.OverdueItem{
	Key: "k", Check: query.CheckNotDeployed, Subject: "api", Service: "api", Env: "prod", Owner: "core",
	What: "sha-6118df8 to prod", Detail: "PR #231 by <bob>, merged 2 h ago", Note: "flux has gone quiet too",
	Ref: "6118df8", URL: "https://github.com/acme/api/pull/231",
}

func TestOverdueReachesOnlyWhoAsked(t *testing.T) {
	sink := Sink{Type: "webhook", URL: "https://x"}
	c, err := Compile([]Subscription{
		{Name: "everything", Sink: sink},
		{Name: "any kind", Match: Match{Kind: "*"}, Sink: sink},
		{Name: "asked", Match: Match{Kind: "overdue"}, Sink: sink},
		{Name: "asked for prod", Match: Match{Kind: "overdue", Env: "prod", Owner: "core"}, Sink: sink},
		{Name: "asked for dev", Match: Match{Kind: "overdue", Env: "dev"}, Sink: sink},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !c.WantOverdue() {
		t.Error("nobody wants overdue things")
	}
	d := NewDispatcher(c, nil)
	names := func() string {
		var out []string
		for len(d.queue) > 0 {
			out = append(out, (<-d.queue).sub.name)
		}
		return strings.Join(out, ", ")
	}
	d.EnqueueOverdue(lateItem)
	if got := names(); got != "asked, asked for prod" {
		t.Errorf("overdue goes to %q", got)
	}
	d.Enqueue(model.Event{Kind: model.KindDeploy, Env: "prod", Owner: "core"}, false)
	if got := names(); got != "everything, any kind" {
		t.Errorf("a deploy goes to %q", got)
	}

	for _, bad := range []Subscription{
		{Match: Match{Kind: "overdue", Status: "failed"}, Sink: sink},
		{Match: Match{Kind: "overdue"}, Sink: Sink{Type: "grafana-annotation", URL: "http://x", Token: "t"}},
	} {
		if _, err := Compile([]Subscription{bad}); err == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
}

func TestOverdueSlackText(t *testing.T) {
	want := "• *Merged, never deployed:* api, <https://github.com/acme/api/pull/231|sha-6118df8 to prod>\n" +
		"> PR #231 by &lt;bob&gt;, merged 2 h ago\n" +
		"> flux has gone quiet too\n" +
		"> <https://wtc.example.com/?change=6118df8|Open in wtc>"
	if got := overdueSlackText(lateItem, overdueURL("https://wtc.example.com/", lateItem)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := overdueSlackText(query.OverdueItem{Check: query.CheckQuiet, Subject: "flux", What: "prod", Detail: "x"}, ""); strings.Contains(got, "Open in wtc") {
		t.Errorf("links to a portal nobody configured: %s", got)
	}
}

func TestOverdueWebhook(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- string(b)
	}))
	defer srv.Close()
	c, err := Compile([]Subscription{{Name: "late", Match: Match{Kind: "overdue"}, Sink: Sink{Type: "webhook", URL: srv.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(c, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Run(ctx)
	d.EnqueueOverdue(lateItem)
	select {
	case body := <-got:
		var p map[string]any
		if err := json.Unmarshal([]byte(body), &p); err != nil || p["notification"] != "late" || p["event"] != nil {
			t.Errorf("%v %s", err, body)
		}
		if item, _ := p["overdue"].(map[string]any); item["what"] != "sha-6118df8 to prod" {
			t.Errorf("%s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing arrived")
	}
}
