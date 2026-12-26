// Package argocd normalizes Argo CD notifications-controller webhooks. There
// is no fixed webhook schema like Flux's eventv1 — the body is templated by
// the operator, and docs/setup/argocd-notifications.yaml ships the canonical
// template this parser targets. Field semantics are verified against captured
// fixtures under testdata/argocd/ (Argo CD v3.4.5 and v3.6.7), never
// documentation memory.
package argocd

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// Notification is the canonical body emitted by the shipped template.
// Nullable fields (revisions, finishedAt, triggeredBy, envLabel,
// operationPhase pre-first-sync) decode as their zero values.
type Notification struct {
	App            string    `json:"app"`
	Project        string    `json:"project"`
	Revision       string    `json:"revision"`  // what Argo CD wants, not what runs; "HEAD" when it couldn't be resolved, "" during an app's first sync
	Revisions      []string  `json:"revisions"` // multi-source apps (2.6+); null for single-source
	SyncStatus     string    `json:"syncStatus"`
	HealthStatus   string    `json:"healthStatus"`
	OperationPhase string    `json:"operationPhase"` // Running | Succeeded | Failed | Error; null before the first sync
	DestServer     string    `json:"destServer"`     // destination *server URL* — NOT an env (never cluster=env for argocd)
	DestNamespace  string    `json:"destNamespace"`
	Cluster        string    `json:"cluster"` // operator-set instance/cluster label (template literal); env fallback for Argo-per-env, "" when unset
	RepoURL        string    `json:"repoURL"`
	SourcePath     string    `json:"sourcePath"`
	TargetRevision string    `json:"targetRevision"`
	StartedAt      time.Time `json:"startedAt"`
	FinishedAt     time.Time `json:"finishedAt"`
	TriggeredBy    string    `json:"triggeredBy"` // empty for API/controller-initiated syncs (observed: always null on kubectl-driven syncs)
	Message        string    `json:"message"`     // what the sync operation said; "" from templates before the field was added
	EnvLabel       string    `json:"envLabel"`    // the Application's `env` label; top tier of env inference

	// What the last sync applied, or was asked for while it runs. "" when nothing
	// was ever synced, nil from a template before the field was added.
	SyncedRevision  *string  `json:"syncedRevision"`
	SyncedRevisions []string `json:"syncedRevisions"` // multi-source apps, in the order of RepoURLs
	RepoURLs        []string `json:"repoURLs"`        // multi-source apps

	// When the app was deleted (RFC3339). "" when it wasn't, nil from a template before
	// the field was added.
	DeletedAt  *string  `json:"deletedAt"`
	Finalizers []string `json:"finalizers"`

	deletedAt time.Time // DeletedAt, zero when it wasn't
}

// OldTemplate reports whether the sender's template only has the wanted revision.
func (n *Notification) OldTemplate() bool { return n.SyncedRevision == nil }

// Missing names what the sender's template should say and doesn't, "" if nothing.
func (n *Notification) Missing() string {
	switch {
	case n.OldTemplate():
		return "which commit was synced"
	case n.DeletedAt == nil:
		return "whether an app was deleted"
	}
	return ""
}

// cascade begins the finalizers that make Argo CD delete what an app deployed.
// Without one, deleting the app leaves all of it running.
const cascade = "resources-finalizer.argocd.argoproj.io"

// removed reports whether the app was deleted with everything it deployed.
func (n *Notification) removed() bool {
	return !n.deletedAt.IsZero() && slices.ContainsFunc(n.Finalizers, func(f string) bool { return strings.HasPrefix(f, cascade) })
}

// justSynced is how long Argo CD may take to compare again after a sync. Until
// then an app is OutOfSync although the wanted revision was just applied.
const justSynced = time.Minute

// deployed returns the commit that the sync is about, "" when unknown, and its repo.
func (n *Notification) deployed(now time.Time) (sha, repoURL string) {
	revision, revisions := n.Revision, n.Revisions
	if !n.OldTemplate() {
		revision, revisions = *n.SyncedRevision, n.SyncedRevisions
	} else if (n.OperationPhase == "Succeeded" || n.HealthStatus == "Degraded") &&
		n.SyncStatus != "Synced" && now.Sub(n.FinishedAt) > justSynced {
		return "", n.RepoURL // may never have been synced
	}
	if shaLike.MatchString(revision) {
		return revision, n.RepoURL
	}
	// Several sources: a chart comes with a version, git with a commit.
	i := slices.IndexFunc(revisions, shaLike.MatchString)
	switch {
	case i < 0:
		return "", n.RepoURL
	case i < len(n.RepoURLs):
		return revisions[i], n.RepoURLs[i]
	default:
		return revisions[i], n.RepoURL
	}
}

// unnamedCluster is what the template called every Argo CD before it left the name
// empty. Nobody means it.
const unnamedCluster = "CHANGEME-argo-instance-name"

// Parse decodes a raw delivery body.
func Parse(raw []byte) (*Notification, error) {
	var n Notification
	if err := json.Unmarshal(raw, &n); err != nil {
		return nil, fmt.Errorf("decode argocd notification: %w", err)
	}
	if n.Cluster == unnamedCluster {
		n.Cluster = ""
	}
	if n.App == "" {
		return nil, fmt.Errorf("argocd notification missing app")
	}
	if n.DeletedAt != nil && *n.DeletedAt != "" {
		at, err := time.Parse(time.RFC3339, *n.DeletedAt)
		if err != nil {
			return nil, fmt.Errorf("argocd notification for %q: deletedAt: %w", n.App, err)
		}
		n.deletedAt = at
	}
	if n.OperationPhase == "" && n.HealthStatus == "" && n.deletedAt.IsZero() {
		return nil, fmt.Errorf("argocd notification for %q carries neither operationPhase nor healthStatus", n.App)
	}
	return &n, nil
}

// shaLike matches a resolved git revision — same shape the where join keys on.
var shaLike = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// repoSlug reduces a git clone URL to the owner/name slug the repo facet holds,
// so an Argo deploy lands under the SAME repo value as the build that produced
// it — github/gitlab report owner/name (gitlab including subgroups), and a raw
// clone URL beside those would split one codebase into two facet entries that
// never join. Handles https/ssh URLs, scp-style git@host:path, and an input
// that is already slug-shaped. Returns "" when no owner/name pair is left:
// unrecognized is unrecognized, never a guess. The raw URL stays on
// Facts.Repo, so rules matching on it are unaffected.
func repoSlug(repoURL string) string {
	s := strings.TrimSpace(repoURL)
	switch {
	case s == "":
		return ""
	case strings.Contains(s, "://"):
		// A real URL: the parser drops the scheme, host:port, and any embedded
		// user:password — credentials must never reach a stored column.
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		s = u.Path
	case strings.Contains(s, ":"):
		// scp-style git@host:owner/name — not a parseable URL.
		_, s, _ = strings.Cut(s, ":")
	}
	s = strings.TrimSuffix(strings.Trim(s, "/"), ".git")
	if !strings.Contains(s, "/") {
		return "" // no owner/name pair — nothing the repo facet can join on
	}
	return s
}

// Normalize maps a notification onto the Event schema + facts, and derives
// the suppression key (Argo can re-notify on resyncs — though its own
// notified-annotation hash gates some repeats; see docs/setup/argocd.md).
//
// The row dedup key is argocd:[<cluster>/]<app>:<startedAt> — one row per
// sync OPERATION, which is the "logical change" for Argo: a retry of
// the same revision is a new change and the ledger must show both attempts.
// The revision isn't part of it: Argo CD has none yet while an app's first sync
// runs, and has the next one as soon as somebody commits.
// Keying on (app, revision) alone froze rows live: a Failed sync followed by
// a Succeeded retry of the same revision could never update the row (equal
// terminal ranks never overwrite — flux avoids this only because reason is
// part of its row key). Within one operation startedAt is constant, so
// Running→Succeeded/Error still upserts a single row. The suppression key
// appends the phase-or-health discriminator so identical re-notifications
// are shed while genuine transitions pass through. A zero startedAt
// (pre-first-sync health events, where operationState is null) leaves the
// revision to tell them apart — folding in receipt time instead would break at-least-once
// idempotency across redeliveries.
//
// healthStatus=Degraded wins over operationPhase: on-health-degraded fires
// carrying the LAST completed sync's phase and startedAt (observed: phase
// stays Succeeded), so it keys onto that operation's row and upserts it to
// status=degraded rather than creating an alert row.
//
// A deleted app is a removal, a row of its own, whatever else the notification says:
// that is about its last sync, or about its health while its resources disappear.
// Argo CD reports the deletion when it begins and never that it is done. The event is
// nil if the app was never synced, since nothing ran then, unless it is Synced all the
// same: then its resources were there before the app.
func Normalize(n *Notification, now time.Time) (*model.Event, normalize.Facts, string) {
	if !n.deletedAt.IsZero() && n.OperationPhase == "" && (!n.removed() || n.SyncStatus != "Synced") {
		return nil, normalize.Facts{}, ""
	}
	degraded := n.HealthStatus == "Degraded"

	status := model.StatusUnknown
	switch {
	case degraded:
		status = model.StatusDegraded
	case n.OperationPhase == "Running":
		status = model.StatusStarted
	case n.OperationPhase == "Succeeded":
		status = model.StatusSucceeded
	case n.OperationPhase == "Failed" || n.OperationPhase == "Error":
		// "Error" = the sync never started applying (e.g. unresolvable
		// path); "Failed" = it applied and a resource/hook failed. Both are
		// a failed deploy for the ledger. Observed live: a nonexistent
		// source path reports Error, not Failed.
		status = model.StatusFailed
	}

	// Source event time: the operation's completion, else its start. Degraded
	// notifications carry the *previous* sync's stale timestamps (health
	// regresses independently of any operation — observed in the fixture), so
	// the degradation is stamped with receipt time instead.
	ts := n.FinishedAt
	if ts.IsZero() {
		ts = n.StartedAt
	}
	if degraded || ts.IsZero() {
		ts = now
	}

	var durationMS *int64
	if !degraded && status != model.StatusStarted && !n.StartedAt.IsZero() && !n.FinishedAt.IsZero() {
		d := n.FinishedAt.Sub(n.StartedAt).Milliseconds()
		durationMS = &d
	}

	// The where join (APPLIED stage) keys on Ref carrying a bare sha, exactly
	// like a Flux reconcile revision.
	ref, repoURL := n.deployed(now)

	app := n.App
	if n.Cluster != "" {
		app = n.Cluster + "/" + app // several Argo CDs may have an app of that name
	}
	opKey := n.StartedAt.UTC().Format(time.RFC3339)
	if n.StartedAt.IsZero() {
		opKey = n.Revision
	}
	dedupKey := fmt.Sprintf("argocd:%s:%s", app, opKey)

	discriminator := n.OperationPhase
	if degraded {
		discriminator = "Degraded"
	}
	suppressKey := dedupKey + ":" + discriminator

	actor := n.TriggeredBy
	if actor == "" {
		actor = "argocd"
	}

	title := fmt.Sprintf("Application %s: sync %s", n.App, n.OperationPhase)
	if degraded {
		title = fmt.Sprintf("Application %s: health Degraded", n.App)
	}

	ev := &model.Event{
		ID:         model.NewID(),
		TS:         ts.UTC(),
		IngestedAt: now.UTC(),
		Source:     model.SourceArgoCD,
		Kind:       model.KindDeploy,
		Status:     status,
		Cluster:    n.Cluster,
		Namespace:  n.DestNamespace,
		// Set here (not left to the engine's Facts.Repo default) so the facet
		// gets owner/name, matching github/gitlab, never the raw clone URL.
		Repo:       repoSlug(repoURL),
		Actor:      actor,
		Ref:        ref,
		Title:      title,
		DurationMS: durationMS,
		DedupKey:   dedupKey,
		Payload:    mustPayload(n, status),
	}
	facts := normalize.Facts{
		Source:     "argocd",
		Repo:       n.RepoURL,
		Cluster:    n.Cluster,
		ObjectKind: "Application",
		ObjectName: n.App,
		Namespace:  n.DestNamespace,
		Reason:     discriminator,
		Project:    n.Project,
		DestServer: n.DestServer,
		SourcePath: n.SourcePath,
		EnvLabel:   n.EnvLabel,
	}
	if n.removed() {
		ev.Kind, ev.Status = model.KindRemoval, model.StatusSucceeded
		ev.Title = fmt.Sprintf("Application %s: deleted", n.App)
		ev.TS, ev.DurationMS = n.deletedAt.UTC(), nil
		ev.Actor = "argocd" // triggeredBy is who synced it last
		if n.OperationPhase != "Succeeded" {
			ev.Ref = "" // not what ran
		}
		ev.DedupKey = fmt.Sprintf("argocd:%s:deleted:%s", app, ev.TS.Format(time.RFC3339))
		ev.Payload = mustPayload(n, ev.Status)
		facts.Reason = "Deleted"
		suppressKey = ev.DedupKey
	}
	return ev, facts, suppressKey
}

// mustPayload keeps the fields the drawer/doctor may want that don't map onto
// Event columns. The raw body is not stored verbatim: the canonical shape is
// ours, so re-marshaling the subset is lossless where it matters and keeps
// the redaction surface small.
func mustPayload(n *Notification, status model.Status) string {
	body := map[string]any{
		"project":        n.Project,
		"revision":       n.Revision,
		"revisions":      n.Revisions,
		"syncStatus":     n.SyncStatus,
		"healthStatus":   n.HealthStatus,
		"operationPhase": n.OperationPhase,
		"destServer":     n.DestServer,
		"repoURL":        n.RepoURL,
		"sourcePath":     n.SourcePath,
		"targetRevision": n.TargetRevision,
	}
	if !n.OldTemplate() {
		body["syncedRevision"] = *n.SyncedRevision
		body["syncedRevisions"] = n.SyncedRevisions
	}
	// A degraded app carries the message of the sync before, which went fine.
	if n.Message != "" && status == model.StatusFailed {
		body["message"] = n.Message
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "" // map of plain values cannot fail; belt and braces
	}
	return string(b)
}
