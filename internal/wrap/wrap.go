// Package wrap implements `wtc wrap -- <command>`: record a started event,
// run the command with inherited stdio, then upsert the terminal status onto
// the same dedup key. wtc must never block operations — a dead server is a
// warning, not a failure (SPEC §5).
package wrap

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/migueljfsc/wtc/internal/client"
	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
)

const (
	// reportTimeout bounds each call to the server, so one that hangs can't
	// hold up the operation.
	reportTimeout = 5 * time.Second
	maxTitleRunes = 120
)

// outputDelay is how long to wait for the output's end after the command's. Something
// that it left running can keep that open forever.
var outputDelay = 10 * time.Second

// Options carry operator overrides; sniffed values fill the gaps.
type Options struct {
	Env     string
	Service string
	Title   string
	Kind    string
}

// Sniffed is what the arg sniffers infer from the wrapped command line.
type Sniffed struct {
	Source    string // helm | terraform | generic
	Kind      string // deploy | removal | infra_change | schema_change | manual
	Title     string // instead of the command line
	Service   string
	Namespace string
	Artifact  string
	ImageTag  string // helm --set image.tag=... when present
	Terraform bool   // enables -json change-summary scanning

	tool *migrator // for a schema_change
}

// Sniff inspects a command line per SPEC §5. Unknown commands wrap fine —
// they just land as source=generic kind=manual.
func Sniff(args []string) Sniffed {
	s := Sniffed{Source: "generic", Kind: "manual"}
	if len(args) == 0 {
		return s
	}
	switch base(args[0]) {
	case "helm":
		sub, rest := firstNonFlag(args[1:])
		switch sub {
		case "upgrade", "install":
		case "uninstall", "delete", "del", "un":
			if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--dry-run") }) {
				return s
			}
			s.Source = "helm"
			s.Kind = "removal"
			s.Namespace = flagValue(args, "-n", "--namespace")
			release, others := firstNonFlag(rest)
			if other, _ := firstNonFlag(others); other == "" {
				s.Service = release
			}
			return s
		default:
			return s
		}
		s.Source = "helm"
		s.Kind = "deploy"
		release, rest2 := firstNonFlag(rest)
		chart, _ := firstNonFlag(rest2)
		s.Service = release
		s.Artifact = chart
		s.Namespace = flagValue(args, "-n", "--namespace")
		for _, set := range flagValues(args, "--set") {
			for _, kv := range strings.Split(set, ",") {
				if v, ok := strings.CutPrefix(kv, "image.tag="); ok {
					s.ImageTag = v
				}
			}
		}
	case "terraform", "tofu":
		sub, _ := firstNonFlag(args[1:])
		if sub != "apply" && sub != "destroy" {
			return s
		}
		s.Source = "terraform"
		s.Kind = "infra_change"
		s.Terraform = true
	default:
		if tool, command := findMigrator(args); tool != nil {
			s.Kind = string(model.KindSchemaChange)
			s.Title = command
			s.tool = tool
		}
	}
	return s
}

func base(cmd string) string {
	if i := strings.LastIndex(cmd, "/"); i >= 0 {
		return cmd[i+1:]
	}
	return cmd
}

// firstNonFlag returns the first argument that isn't a flag or a flag value,
// plus the remainder after it. Heuristic: a token starting with '-' consumes
// the next token when it doesn't contain '=' (best effort; helm flags with
// separate values are the common case).
func firstNonFlag(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && i+1 < len(args) && isFlagWithValue(a) {
				i++ // skip the flag's value
			}
			continue
		}
		return a, args[i+1:]
	}
	return "", nil
}

// isFlagWithValue lists the common helm/terraform flags that take a separate
// value; boolean flags (--wait, --atomic, -auto-approve) must not swallow the
// next token.
func isFlagWithValue(flag string) bool {
	switch strings.TrimLeft(flag, "-") {
	case "n", "namespace", "f", "values", "set", "set-string", "set-file",
		"version", "kube-context", "kubeconfig", "timeout", "cascade", "description", "var", "var-file":
		return true
	}
	return false
}

func flagValue(args []string, names ...string) string {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1]
			}
			if v, ok := strings.CutPrefix(a, n+"="); ok {
				return v
			}
		}
	}
	return ""
}

func flagValues(args []string, name string) []string {
	var out []string
	for i, a := range args {
		if a == name && i+1 < len(args) {
			out = append(out, args[i+1])
		} else if v, ok := strings.CutPrefix(a, name+"="); ok {
			out = append(out, v)
		}
	}
	return out
}

// tfSummary counts resources from terraform's -json change_summary line.
type tfSummary struct {
	Add    int
	Change int
	Remove int
	seen   bool
}

// Run executes the wrapped command and reports its lifecycle. Returns the
// command's exit code — wrap is transparent to scripts.
func Run(ctx context.Context, c *client.Client, opts Options, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "wtc wrap: no command given (usage: wtc wrap [flags] -- <command...>)")
		return 2
	}
	sniffed := Sniff(args)

	title := cmp.Or(opts.Title, sniffed.Title, truncate(strings.Join(args, " "), maxTitleRunes))

	dedupKey := "local:" + model.NewID()
	req := generic.Request{
		Source:    sniffed.Source,
		Kind:      cmp.Or(opts.Kind, sniffed.Kind),
		Status:    string(model.StatusStarted),
		Env:       opts.Env,
		Service:   cmp.Or(opts.Service, sniffed.Service),
		Namespace: sniffed.Namespace,
		Artifact:  sniffed.Artifact,
		Title:     title,
		DedupKey:  dedupKey,
	}

	// Best effort: a dead wtc server must never block the operation.
	if err := report(ctx, c, req); err != nil {
		_, _ = fmt.Fprintf(stderr, "wtc wrap: server unreachable, running anyway: %v\n", err)
	}

	cmd := exec.CommandContext(ctx, args[0], args[1:]...) //nolint:gosec // wrapping arbitrary operator commands is the feature
	cmd.Stdin = os.Stdin
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = outputDelay
	// The output still goes to where it would, and is read on the way. Of a plan only the
	// counts are kept, and of migrations the names.
	var summary tfSummary
	var log *migrationLog
	var readers []*lineWriter
	reading := func(to io.Writer, line func(string)) io.Writer {
		r := &lineWriter{line: line}
		readers = append(readers, r)
		return io.MultiWriter(to, r)
	}
	switch {
	case sniffed.Terraform && hasJSONFlag(args):
		cmd.Stdout = reading(stdout, summary.read)
	case sniffed.tool != nil && sniffed.tool.readable(args):
		log = &migrationLog{tool: sniffed.tool, args: args}
		cmd.Stdout = reading(stdout, func(line string) { log.read(line, true) })
		cmd.Stderr = reading(stderr, func(line string) { log.read(line, false) })
	}

	start := time.Now()
	err := runForwardingSignals(cmd)
	durationMS := time.Since(start).Milliseconds()
	for _, r := range readers {
		r.flush()
	}

	exitCode := 0
	status := model.StatusSucceeded
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) { // that one ended well
		status = model.StatusFailed
		exitCode = exitCodeOf(err)
	}

	if summary.seen {
		req.Title = fmt.Sprintf("%s (+%d ~%d -%d)", title, summary.Add, summary.Change, summary.Remove)
	}
	req.Status = string(status)
	req.DurationMS = &durationMS
	req.Details = map[string]any{"exit_code": exitCode}
	if sniffed.ImageTag != "" {
		req.Details["image_tag"] = sniffed.ImageTag
	}
	if summary.seen {
		req.Details["tf_add"], req.Details["tf_change"], req.Details["tf_remove"] =
			summary.Add, summary.Change, summary.Remove
	}
	if log != nil {
		did := log.result(status == model.StatusSucceeded)
		req.Title = did.title(title)
		if did.nothing {
			req.Kind = string(model.KindReconcile)
		}
		if names := did.changes(); len(names) > 0 {
			req.Details["changes"] = names
		}
		if did.failed != "" {
			req.Details["message"] = fmt.Sprintf("It failed at %s and ended with exit code %d.", did.failed, exitCode)
		}
	}
	if sniffed.ImageTag != "" && sniffed.Artifact != "" {
		req.Artifacts = []string{sniffed.Artifact + ":" + sniffed.ImageTag}
	}

	// Tried even when the first report failed: the server may be back by now.
	if err := report(ctx, c, req); err != nil {
		_, _ = fmt.Fprintf(stderr, "wtc wrap: failed to report completion: %v\n", err)
	}
	return exitCode
}

func report(ctx context.Context, c *client.Client, req generic.Request) error {
	ctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	_, err := c.IngestGeneric(ctx, req)
	return err
}

// runForwardingSignals runs cmd and keeps wtc alive until it exits, so an
// interrupted operation is still recorded. SIGTERM is sent to wtc alone and gets
// passed on. Ctrl-C already reaches the whole process group, and a second
// SIGINT makes terraform abort without saving its state, so that one is not.
func runForwardingSignals(cmd *exec.Cmd) error {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case err := <-done:
			return err
		case sig := <-signals:
			if sig == syscall.SIGTERM {
				_ = cmd.Process.Signal(sig) // fails only when it already exited
			}
		}
	}
}

// exitCodeOf follows the shell: 128+n for a command killed by signal n, and 1
// when it could not run at all.
func exitCodeOf(err error) int {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return 1
	}
	if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return exit.ExitCode()
}

func truncate(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-3]) + "..."
}

func hasJSONFlag(args []string) bool {
	for _, a := range args {
		if a == "-json" || a == "--json" {
			return true
		}
	}
	return false
}

// read picks the change_summary line out of terraform's -json output.
func (s *tfSummary) read(raw string) {
	var line struct {
		Type    string `json:"type"`
		Changes struct {
			Add    int `json:"add"`
			Change int `json:"change"`
			Remove int `json:"remove"`
		} `json:"changes"`
	}
	if json.Unmarshal([]byte(raw), &line) == nil && line.Type == "change_summary" {
		s.Add, s.Change, s.Remove = line.Changes.Add, line.Changes.Change, line.Changes.Remove
		s.seen = true
	}
}
