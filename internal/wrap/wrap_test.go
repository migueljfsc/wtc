package wrap

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/client"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/server"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

func TestSniff(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want Sniffed
	}{
		{
			name: "helm upgrade with namespace and image tag",
			args: strings.Fields("helm upgrade pr-123 ./charts/app -n pr-123 --set image.tag=sha-abc1234,replicas=2 --wait"),
			want: Sniffed{Source: "helm", Kind: "deploy", Service: "pr-123", Namespace: "pr-123", Artifact: "pr-123:sha-abc1234", ImageTag: "sha-abc1234"},
		},
		{
			name: "helm install with flag-separated values before positionals",
			args: strings.Fields("helm install -n edge --values v.yaml myapp repo/chart"),
			want: Sniffed{Source: "helm", Kind: "deploy", Service: "myapp", Namespace: "edge", Artifact: "repo/chart"},
		},
		{
			name: "helm uninstall",
			args: strings.Fields("helm uninstall --cascade foreground pr-123 -n pr-123 --wait"),
			want: Sniffed{Source: "helm", Kind: "removal", Service: "pr-123", Namespace: "pr-123"},
		},
		{
			name: "helm uninstall of two releases names no service",
			args: strings.Fields("helm delete api web"),
			want: Sniffed{Source: "helm", Kind: "removal"},
		},
		{
			name: "helm uninstall that only tries",
			args: strings.Fields("helm uninstall api --dry-run"),
			want: Sniffed{Source: "generic", Kind: "manual"},
		},
		{
			name: "helm rollback",
			args: strings.Fields("helm --kube-context prod rollback --wait -nshop api 3"),
			want: Sniffed{Source: "helm", Kind: "rollback", Service: "api", Namespace: "shop"},
		},
		{
			name: "helm rollback that only tries",
			args: strings.Fields("helm rollback api 3 --dry-run=server"),
			want: Sniffed{Source: "generic", Kind: "manual"},
		},
		{
			name: "helm upgrade that only tries",
			args: strings.Fields("helm upgrade api ./chart --dry-run"),
			want: Sniffed{Source: "generic", Kind: "manual"},
		},
		{
			name: "helm upgrade that says it's no try",
			args: strings.Fields("helm upgrade api ./chart --dry-run=none"),
			want: Sniffed{Source: "helm", Kind: "deploy", Service: "api", Artifact: "./chart"},
		},
		{
			name: "helm upgrade with a repository and credentials",
			args: strings.Fields("helm upgrade --install --repo https://charts.example.com --username bob --post-renderer ./patch.sh ingress ingress-nginx"),
			want: Sniffed{Source: "helm", Kind: "deploy", Service: "ingress", Artifact: "ingress-nginx"},
		},
		{
			name: "helm install that makes up a name",
			args: strings.Fields("helm install ./chart --generate-name"),
			want: Sniffed{Source: "helm", Kind: "deploy", Artifact: "./chart"},
		},
		{
			name: "helm non-deploy subcommand stays generic",
			args: strings.Fields("helm list -A"),
			want: Sniffed{Source: "generic", Kind: "manual"},
		},
		{
			name: "terraform apply",
			args: strings.Fields("terraform apply -auto-approve -json"),
			want: Sniffed{Source: "terraform", Kind: "infra_change", Terraform: true},
		},
		{
			name: "tofu destroy",
			args: strings.Fields("tofu destroy -auto-approve"),
			want: Sniffed{Source: "terraform", Kind: "infra_change", Terraform: true},
		},
		{
			name: "terraform plan is not a change",
			args: strings.Fields("terraform plan"),
			want: Sniffed{Source: "generic", Kind: "manual"},
		},
		{
			name: "arbitrary command",
			args: strings.Fields("./restart.sh deploy/app"),
			want: Sniffed{Source: "generic", Kind: "manual"},
		},
		{
			name: "full path helm binary",
			args: strings.Fields("/usr/local/bin/helm upgrade rel ./c"),
			want: Sniffed{Source: "helm", Kind: "deploy", Service: "rel", Artifact: "./c"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Sniff(tt.args); got != tt.want {
				t.Errorf("Sniff(%v)\n got %+v\nwant %+v", tt.args, got, tt.want)
			}
		})
	}
}

func newTestBackend(t *testing.T) (*client.Client, *store.Store) {
	t.Helper()
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.New(st, server.Options{Tokens: []string{"t"}}, slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(func() { srv.Close(); _ = st.Close() })
	return client.New(srv.URL, "t"), st
}

func TestRunLifecycle(t *testing.T) {
	c, st := newTestBackend(t)
	var out, errBuf bytes.Buffer

	code := Run(context.Background(), c, Options{Env: "pr-123"},
		[]string{"sh", "-c", "echo doing work"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "doing work") {
		t.Errorf("stdout not inherited: %q", out.String())
	}

	events, _, err := st.ListEvents(context.Background(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d rows, want 1 (started upserted to terminal)", len(events))
	}
	ev := events[0]
	if ev.Status != model.StatusSucceeded || ev.Env != "pr-123" {
		t.Errorf("status/env = %s/%s", ev.Status, ev.Env)
	}
	if ev.DurationMS == nil {
		t.Error("duration missing")
	}
	if !strings.Contains(ev.Payload, `"exit_code":0`) {
		t.Errorf("payload = %q, want exit_code", ev.Payload)
	}
}

func TestRunFailurePropagatesExitCode(t *testing.T) {
	c, st := newTestBackend(t)
	var out, errBuf bytes.Buffer

	code := Run(context.Background(), c, Options{},
		[]string{"sh", "-c", "exit 3"}, &out, &errBuf)
	if code != 3 {
		t.Fatalf("exit code = %d, want 3 (transparent passthrough)", code)
	}
	events, _, _ := st.ListEvents(context.Background(), store.Filter{})
	if len(events) != 1 || events[0].Status != model.StatusFailed {
		t.Fatalf("events = %+v, want one failed", events)
	}
	if !strings.Contains(events[0].Payload, `"exit_code":3`) {
		t.Errorf("payload = %q", events[0].Payload)
	}
}

func TestRunServerDownStillRuns(t *testing.T) {
	c := client.New("http://127.0.0.1:1", "t") // nothing listens here
	var out, errBuf bytes.Buffer

	code := Run(context.Background(), c, Options{},
		[]string{"sh", "-c", "echo survived"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d — a dead server must never block the command", code)
	}
	if !strings.Contains(out.String(), "survived") {
		t.Errorf("command did not run: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "unreachable") {
		t.Errorf("expected an unreachable warning, got %q", errBuf.String())
	}
}

// fakeTerraform puts a script named terraform on disk, so Run sniffs it as one.
func fakeTerraform(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "terraform")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil { //nolint:gosec // must be executable
		t.Fatal(err)
	}
	return path
}

// runWithin fails the test instead of hanging it when Run never returns.
func runWithin(t *testing.T, limit time.Duration, c *client.Client, args []string) int {
	t.Helper()
	done := make(chan int, 1)
	go func() {
		var out, errBuf bytes.Buffer
		done <- Run(context.Background(), c, Options{Actor: "alice"}, args, &out, &errBuf)
	}()
	select {
	case code := <-done:
		return code
	case <-time.After(limit):
		t.Fatalf("Run did not return within %s", limit)
		return 0
	}
}

func onlyEvent(t *testing.T, st *store.Store) model.Event {
	t.Helper()
	events, _, err := st.ListEvents(context.Background(), store.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	return events[0]
}

// Terraform mixes plain lines into its -json output (provider warnings, wrapper
// scripts). They must neither block the command nor hide the change summary.
func TestRunTerraformPlainLinesDoNotBlock(t *testing.T) {
	c, st := newTestBackend(t)
	tf := fakeTerraform(t, `echo 'Warning: not json'
sleep 0.1
echo 'still not json'
sleep 0.1
echo '{"@message":"Plan: 9 to add, 0 to change, 0 to destroy.","type":"change_summary"}'
echo '{"@message":"Apply complete! Resources: 2 added, 1 changed, 0 destroyed.","type":"change_summary"}'
`)
	if code := runWithin(t, 5*time.Second, c, []string{tf, "apply", "-json"}); code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if ev := onlyEvent(t, st); !strings.HasSuffix(ev.Title, "(+2 ~1 -0)") {
		t.Errorf("title = %q, want the change counts", ev.Title)
	}
}

// Ctrl-C reaches the command and wtc alike. wtc has to outlive it, or the event
// stays "started" forever.
func TestRunInterruptedReportsFailure(t *testing.T) {
	c, st := newTestBackend(t)
	code := runWithin(t, 5*time.Second, c, []string{"sh", "-c", "kill -INT $PPID; sleep 0.2; exit 130"})
	if code != 130 {
		t.Fatalf("exit code = %d, want 130", code)
	}
	if ev := onlyEvent(t, st); ev.Status != model.StatusFailed {
		t.Errorf("status = %s, want failed", ev.Status)
	}
}

// A CI runner cancelling a job signals only wtc, which must pass it on.
func TestRunForwardsTerm(t *testing.T) {
	c, st := newTestBackend(t)
	code := runWithin(t, 5*time.Second, c, []string{"sh", "-c", "kill -TERM $PPID; exec sleep 30"})
	if code != 143 {
		t.Fatalf("exit code = %d, want 143 (128 + SIGTERM)", code)
	}
	if ev := onlyEvent(t, st); ev.Status != model.StatusFailed {
		t.Errorf("status = %s, want failed", ev.Status)
	}
}

// The server can come back while a long command runs.
func TestRunReportsWhenServerRecovers(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	api := server.New(st, server.Options{Tokens: []string{"t"}}, slog.New(slog.DiscardHandler)).Handler()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			http.Error(w, "restarting", http.StatusBadGateway)
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer srv.Close()

	runWithin(t, 5*time.Second, client.New(srv.URL, "t"), []string{"true"})
	if ev := onlyEvent(t, st); ev.Status != model.StatusSucceeded {
		t.Errorf("status = %s, want succeeded", ev.Status)
	}
}
