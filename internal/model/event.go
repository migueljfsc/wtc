// Package model defines the normalized Event — the single schema every
// ingest source is mapped onto — plus its enums and validation.
package model

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"
)

// Source identifies the system a change event originated from.
type Source string

const (
	SourceGitHub       Source = "github"
	SourceGitLab       Source = "gitlab"
	SourceFlux         Source = "flux"
	SourceArgoCD       Source = "argocd"
	SourceHelm         Source = "helm"
	SourceKubectl      Source = "kubectl"
	SourceTerraform    Source = "terraform"
	SourceManual       Source = "manual"
	SourceGeneric      Source = "generic"
	SourceAlertmanager Source = "alertmanager"
)

var validSources = map[Source]bool{
	SourceGitHub: true, SourceGitLab: true, SourceFlux: true, SourceArgoCD: true, SourceHelm: true,
	SourceKubectl: true, SourceTerraform: true, SourceManual: true, SourceGeneric: true, SourceAlertmanager: true,
}

// registeredSources holds operator-declared mapping-webhook source names.
// Each configured `sources.webhooks[].name` becomes a first-class source
// so it appears under its real name in `wtc log --source <name>`, facets, and
// doctor per-source health — the vendor-neutral UX. Populated once at config
// load, before serving; the RWMutex keeps ValidSource race-safe if a future
// caller ever registers concurrently.
var (
	registeredMu    sync.RWMutex
	registeredNames = map[Source]bool{}
)

// RegisterSource marks name as a valid source in addition to the built-in
// enum. Idempotent. Intended for mapping-webhook names declared in trusted
// config (never from untrusted request bodies).
func RegisterSource(name Source) {
	registeredMu.Lock()
	registeredNames[name] = true
	registeredMu.Unlock()
}

// BuiltinSource reports whether s is one of the compiled-in sources (not a
// registered mapping-webhook name). Used to reject a webhook name that would
// shadow a first-class ingest path.
func BuiltinSource(s Source) bool { return validSources[s] }

// ValidSource reports whether s is a known built-in or registered source.
func ValidSource(s Source) bool {
	if validSources[s] {
		return true
	}
	registeredMu.RLock()
	ok := registeredNames[s]
	registeredMu.RUnlock()
	return ok
}

// Kind classifies what a change event represents. See SPEC §1 for semantics.
type Kind string

const (
	KindBuild        Kind = "build"
	KindMerge        Kind = "merge"
	KindPush         Kind = "push"
	KindDeploy       Kind = "deploy"
	KindConfigChange Kind = "config_change"
	KindInfraChange  Kind = "infra_change"
	KindSchemaChange Kind = "schema_change" // of a database
	KindRollback     Kind = "rollback"      // went back to an earlier version where it runs; a merged revert is a merge
	KindRemoval      Kind = "removal"       // ref and artifact are what ran until then
	KindReconcile    Kind = "reconcile"     // a GitOps engine or a migration tool ran, and changed nothing
	KindAlert        Kind = "alert"
	KindManual       Kind = "manual"
)

var validKinds = map[Kind]bool{
	KindBuild: true, KindMerge: true, KindPush: true, KindDeploy: true,
	KindConfigChange: true, KindInfraChange: true, KindSchemaChange: true, KindRollback: true,
	KindRemoval: true, KindReconcile: true, KindAlert: true, KindManual: true,
}

// Kinds lists the known kinds by name.
func Kinds() []string { return names(validKinds) }

// NoEnvKinds are the kinds that happen before a change reaches an environment,
// so an empty env is normal for them. A merge that bumps one env's manifests
// still gets that env.
var NoEnvKinds = []Kind{KindBuild, KindMerge, KindPush}

// DeployKinds are the kinds that decide which version runs somewhere.
var DeployKinds = []Kind{KindDeploy, KindRollback}

// Deploys reports whether k is one of DeployKinds.
func (k Kind) Deploys() bool { return slices.Contains(DeployKinds, k) }

// ValidKind reports whether k is a known kind.
func ValidKind(k Kind) bool { return validKinds[k] }

// Status is the lifecycle state of a logical change.
type Status string

const (
	StatusStarted   Status = "started"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusDegraded  Status = "degraded" // post-deploy health regression (argocd on-health-degraded)
	StatusUnknown   Status = "unknown"
)

// Broken reports whether the change didn't work out.
func (s Status) Broken() bool { return s == StatusFailed || s == StatusDegraded }

var validStatuses = map[Status]bool{
	StatusStarted: true, StatusSucceeded: true, StatusFailed: true,
	StatusDegraded: true, StatusUnknown: true,
}

// Statuses lists the known statuses by name.
func Statuses() []string { return names(validStatuses) }

func names[T ~string](set map[T]bool) []string {
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, string(v))
	}
	slices.Sort(out)
	return out
}

// ValidStatus reports whether s is a known status.
func ValidStatus(s Status) bool { return validStatuses[s] }

// StatusRank orders statuses for the upsert rule (SPEC §1): an incoming event
// overwrites a stored one only when its rank STRICTLY outranks the stored
// rank, so a late-arriving "started" never regresses a completed row and a
// stale equal-rank terminal event never flips succeeded↔failed. "degraded"
// outranks the terminal pair: a health regression is observed AFTER the sync
// operation's row already completed and must win the upsert; recovery becomes
// visible on the next operation's row. The incoming side is bound as a
// query parameter; the stored side is the SQL CASE in store.upsertSQL — keep
// the two in sync.
func StatusRank(s Status) int {
	switch s {
	case StatusDegraded:
		return 3
	case StatusSucceeded, StatusFailed:
		return 2
	case StatusStarted:
		return 1
	default:
		return 0
	}
}

// Event is one logical change. One row in the events table; status
// transitions update the row in place (keyed by DedupKey).
type Event struct {
	ID         string    `json:"id"`
	TS         time.Time `json:"ts"`          // source event time, UTC
	IngestedAt time.Time `json:"ingested_at"` // when wtc stored it, UTC
	Source     Source    `json:"source"`
	Kind       Kind      `json:"kind"`
	Status     Status    `json:"status"`
	Env        string    `json:"env"` // "" = unmapped, surfaced by doctor
	Cluster    string    `json:"cluster"`
	Namespace  string    `json:"namespace"`
	Service    string    `json:"service"`
	Repo       string    `json:"repo"`  // source repo (owner/name); "" for flux (its payloads name no repo)
	Owner      string    `json:"owner"` // owning team, inferred from service via the catalog; "" when unmapped
	Actor      string    `json:"actor"`
	Ref        string    `json:"ref"`      // git sha / revision
	Artifact   string    `json:"artifact"` // primary artifact, e.g. registry/app:tag
	Title      string    `json:"title"`
	URL        string    `json:"url"`
	DurationMS *int64    `json:"duration_ms,omitempty"`
	DedupKey   string    `json:"dedup_key"`
	Payload    string    `json:"payload,omitempty"` // redacted raw JSON
	Facts      string    `json:"facts,omitempty"`   // redacted ingest-time rule facts + pre-rules snapshot (for `wtc explain`); "" = not recorded
	Places     []Place   `json:"places,omitempty"`  // every place it changes, when Env, Cluster, Service and Owner can't name them all

	// Never stored, but looked up:
	Deployed *Deployed `json:"deployed,omitempty"` // of a deploy or rollback
	Deploys  []string  `json:"deploys,omitempty"`  // ids of what a merge or push led to, once it is everywhere it should be
}

// JoinMerges leaves out the merges and pushes with a deploy in the list: they are one
// change. A deploy that names nobody gets who asked for it.
func JoinMerges(events []Event) []Event {
	at := make(map[string]int, len(events))
	for i, e := range events {
		at[e.ID] = i
	}
	out, joined := slices.Clone(events), map[string]bool{}
	for _, e := range events {
		for _, id := range e.Deploys {
			i, listed := at[id]
			if !listed {
				continue
			}
			joined[e.ID] = true
			if out[i].Actor == "" {
				out[i].Actor = e.Actor
			}
		}
	}
	return slices.DeleteFunc(out, func(e Event) bool { return joined[e.ID] })
}

// Deployed is what a deploy or rollback brought. A GitOps engine only names the commit of
// its manifests, so this comes from the events around it.
type Deployed struct {
	Version string `json:"version"`       // the image tag, or the best that is known
	Ref     string `json:"ref,omitempty"` // the commit of the change below or, failing that, of the version
	// The newest change that came with it, empty when that isn't known or the event's own
	// title says more.
	Number string `json:"number,omitempty"` // of the pull request, or the short sha
	Title  string `json:"title,omitempty"`
	Author string `json:"author,omitempty"`
	URL    string `json:"url,omitempty"`

	Unknown bool `json:"-"` // nobody has told of the change yet
}

// Headline is what to call an event in a list: a deploy by the change that it brought, if
// that is known.
func (e *Event) Headline() string {
	if e.Deployed == nil || e.Deployed.Title == "" {
		return e.Title
	}
	back, by := "", e.Deployed.Number
	if e.Kind == KindRollback {
		back = "back to "
	}
	if e.Deployed.Author != "" {
		by += " by " + e.Deployed.Author
	}
	return back + e.Deployed.Title + " (" + strings.TrimSpace(by) + ")"
}

// Link is where to read more about what Headline names.
func (e *Event) Link() string {
	if e.Deployed != nil && e.Deployed.Title != "" && e.Deployed.URL != "" {
		return e.Deployed.URL
	}
	return e.URL
}

// How the title of a Flux deploy ends when it says something that the version doesn't.
const (
	AlreadyRunning = "already running" // it WasThere
	PutBack        = "put its own version back"
	Missed         = "deployed while wtc wasn't listening"
	Undone         = "outside of git, undone"
)

// WasThere reports whether a deploy only says what ran when wtc first heard of a Flux
// object. That tells what runs where, but nobody knows when it was deployed.
func (e *Event) WasThere() bool {
	return e.Source == SourceFlux && strings.HasSuffix(e.Title, ": "+AlreadyRunning)
}

// ManagedBy is the Flux object that applies what a deploy by hand changed, and so undoes it,
// as in "Kustomization/shop/api". It is empty if the deploy doesn't say.
func (e *Event) ManagedBy() string {
	var said struct {
		ManagedBy string `json:"managed_by"`
	}
	_ = json.Unmarshal([]byte(e.Payload), &said) // others may use the word for something else
	return said.ManagedBy
}

// Artifacts are all the images that a deploy brought or a build made, empty when it doesn't
// say.
func (e *Event) Artifacts() []string {
	var said struct {
		Artifacts []string `json:"artifacts"`
	}
	_ = json.Unmarshal([]byte(e.Payload), &said) // others may use the word for something else
	return said.Artifacts
}

// revert matches the titles that git hosts and Conventional Commits give a change that
// undoes another one.
var revert = regexp.MustCompile(`(?i)^(?:(?:PR #|MR !)\d+ merged: )?revert\b`)

// Reverts reports whether a merge undoes an earlier one, going by its title.
func (e *Event) Reverts() bool { return e.Kind == KindMerge && revert.MatchString(e.Title) }

// Began is when the event started to matter for correlation. A resolved alert's
// TS is when it ended (its row is updated in place), so this goes back by its
// duration; for everything else it is TS.
func (e *Event) Began() time.Time {
	if e.Kind == KindAlert && e.Status == StatusSucceeded && e.DurationMS != nil && *e.DurationMS > 0 {
		return e.TS.Add(-time.Duration(*e.DurationMS) * time.Millisecond)
	}
	return e.TS
}

// What every database can index, in characters.
const (
	maxName = 512
	maxKey  = 768
)

// Validate checks the invariants every event must satisfy before storage.
func (e *Event) Validate() error {
	switch {
	case e.ID == "":
		return fmt.Errorf("event: id is required")
	case e.TS.IsZero():
		return fmt.Errorf("event: ts is required")
	case e.IngestedAt.IsZero():
		return fmt.Errorf("event: ingested_at is required")
	case e.Title == "":
		return fmt.Errorf("event: title is required")
	case e.DedupKey == "":
		return fmt.Errorf("event: dedup_key is required")
	}
	if !ValidSource(e.Source) {
		return fmt.Errorf("event: invalid source %q", e.Source)
	}
	if !ValidKind(e.Kind) {
		return fmt.Errorf("event: invalid kind %q", e.Kind)
	}
	if !ValidStatus(e.Status) {
		return fmt.Errorf("event: invalid status %q", e.Status)
	}
	for _, f := range []struct {
		name, value string
		limit       int
	}{
		{"dedup_key", e.DedupKey, maxKey},
		{"source", string(e.Source), maxName},
		{"env", e.Env, maxName},
		{"cluster", e.Cluster, maxName},
		{"namespace", e.Namespace, maxName},
		{"service", e.Service, maxName},
		{"repo", e.Repo, maxName},
		{"owner", e.Owner, maxName},
		{"actor", e.Actor, maxName},
		{"ref", e.Ref, maxName},
	} {
		if n := utf8.RuneCountInString(f.value); n > f.limit {
			return fmt.Errorf("event: %s has %d characters, and %d is the most", f.name, n, f.limit)
		}
	}
	return nil
}

// NewID returns a fresh ULID string. ulid.Make uses the library's pooled
// monotonic entropy — no per-call crypto/rand read, and same-millisecond IDs
// stay ordered, which stabilizes the (ts, id) pagination tiebreak.
func NewID() string {
	return ulid.Make().String()
}

// tsLayout is RFC3339 with fixed millisecond precision so stored strings sort
// lexicographically. Mixed-precision RFC3339 (some values with fractional
// seconds, some without) does NOT sort correctly as text.
const tsLayout = "2006-01-02T15:04:05.000Z07:00"

// FormatTS renders t as the canonical stored timestamp (UTC, milliseconds).
func FormatTS(t time.Time) string { return t.UTC().Format(tsLayout) }

// ParseTS parses a stored or user-supplied RFC3339 timestamp.
func ParseTS(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse timestamp %q: %w", s, err)
	}
	return t.UTC(), nil
}
