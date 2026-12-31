// Package flux normalizes notification-controller events. Payload structs are
// verified against captured fixtures under testdata/flux/, never documentation
// memory for this shape.
package flux

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// Event is the notification-controller payload (eventv1 shape, as captured).
type Event struct {
	InvolvedObject struct {
		Kind      string `json:"kind"`
		Namespace string `json:"namespace"`
		Name      string `json:"name"`
		UID       string `json:"uid"`
	} `json:"involvedObject"`
	Severity  string            `json:"severity"` // info | error
	Timestamp time.Time         `json:"timestamp"`
	Message   string            `json:"message"`
	Reason    string            `json:"reason"`
	Metadata  map[string]string `json:"metadata"` // cluster (Alert eventMetadata), revision, originRevision, annotations …

	// Tags are the installation's tag_patterns, which can find a commit in the name of
	// an OCI artifact. Not part of the payload.
	Tags *normalize.TagResolver `json:"-"`
}

// Parse decodes a raw delivery body.
func Parse(raw []byte) (*Event, error) {
	var ev Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		return nil, fmt.Errorf("decode flux event: %w", err)
	}
	if ev.InvolvedObject.Kind == "" || ev.InvolvedObject.Name == "" {
		return nil, fmt.Errorf("flux event missing involvedObject kind/name")
	}
	return &ev, nil
}

// gitRevision matches Flux revision strings like "master@sha1:46b93c87…" and
// captures the bare sha, which is what merge/push events carry in ref — the
// join `wtc where` depends on. There is no branch if the source is pinned to a commit.
var gitRevision = regexp.MustCompile(`(?:^|@)sha1:([0-9a-f]{7,40})$`)

// wholeCommit matches a commit by itself or after a branch, as in "main/46b93c87…".
// Only a full one: a date can look like a short one.
var wholeCommit = regexp.MustCompile(`(?:^|/)([0-9a-f]{40})$`)

// What people write into annotations event.toolkit.fluxcd.io/<key> of an object is in
// the metadata of its events. These keys are the ones that Flux's own notifications for
// pull requests go by.
var (
	bareCommit    = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	changeRequest = regexp.MustCompile(`^[0-9]+$`)
	webAddress    = regexp.MustCompile(`^https?://\S+$`)
)

// annotated returns what the object says about itself, "" unless it has that form.
func (fe *Event) annotated(key string, form *regexp.Regexp) string {
	if v := fe.Metadata[key]; form.MatchString(v) {
		return v
	}
	return ""
}

// commit returns the git commit that an object is made of, "" if the event doesn't
// say. The object itself knows best: that is the application's commit, not the one of
// the manifests. The revision of manifests from an OCI registry is a digest. Where they came
// from is what CI wrote into the artifact, with `flux push artifact --revision` or as
// the annotation org.opencontainers.image.revision.
func (fe *Event) commit() string {
	if commit := fe.annotated("commit", bareCommit); commit != "" {
		return commit
	}
	revision, origin := fe.Metadata["revision"], fe.Metadata["originRevision"]
	if m := gitRevision.FindStringSubmatch(revision); m != nil {
		return m[1]
	}
	if fe.InvolvedObject.Kind != "Kustomization" || !strings.Contains(revision, "sha256:") {
		return ""
	}
	for _, re := range []*regexp.Regexp{gitRevision, wholeCommit} {
		if m := re.FindStringSubmatch(origin); m != nil {
			return m[1]
		}
	}
	if fe.Tags == nil {
		return ""
	}
	tag, _, tagged := strings.Cut(revision, "@sha256:")
	if !tagged {
		tag = "" // pinned by digest, which is no commit
	}
	return cmp.Or(fe.Tags.Resolve(origin), fe.Tags.Resolve(tag))
}

// chartFromGit finds the commit in the version of a chart from a GitRepository with
// reconcileStrategy: Revision, as in "1.0.0+448665d2d977". With valuesFiles, ".1" follows.
var chartFromGit = regexp.MustCompile(`\+([0-9a-f]{12})(\.[0-9]+)?$`)

// chartCommit returns the git commit of a HelmRelease's chart, "" if the event doesn't
// say. A chart from an OCI registry has its digest in the same place.
func (fe *Event) chartCommit() string {
	m := chartFromGit.FindStringSubmatch(fe.Metadata["revision"])
	if m == nil || fe.InvolvedObject.Kind != "HelmRelease" || fe.Metadata["oci-digest"] != "" {
		return ""
	}
	return m[1]
}

// Key is how the dedup keys of all entries about an object begin.
func Key(cluster, kind, namespace, name string) string {
	return fmt.Sprintf("flux:%s:%s/%s/%s:", cluster, kind, namespace, name)
}

// noOutcome are reasons of events that come before an outcome, which follows as an
// event of its own.
var noOutcome = map[string]bool{"Progressing": true, "ProgressingWithRetry": true}

// notReady is the reason of an event about an object that waits until others are ready. It
// comes every 5 minutes. That of a HelmRelease names the other one, that of a Kustomization
// only says when it looks again.
const notReady = "DependencyNotReady"

const lookAgain = "Dependencies do not meet ready condition, retrying in "

// helmAction matches the reasons of what helm-controller does to a release. It
// reports each action once; everything else is a state, reported again and again.
var helmAction = regexp.MustCompile(`^(Install|Upgrade|Rollback|Uninstall|Test)(Succeeded|Failed)$`)

// pruned matches what kustomize-controller says when it deletes a Kustomization: the
// objects that it had applied, and what became of them. It does so with the reason of
// the last reconcile.
var pruned = regexp.MustCompile(`^(\S+ (deleted|skipped)\n)*\S+ deleted(\n\S+ (deleted|skipped))*$`)

// Normalize maps a notification event onto the Event schema + facts.
// kind=deploy: a reconcile applies change to a runtime env. kind=removal: it was the
// last one, or an uninstall. kind=manual: somebody else changed a release. severity info → succeeded, error → failed (reconciles
// report outcomes), and started for what a Kustomization is applying. Events that say
// neither return nil.
//
// The dedup key ends in the event's own time: an object can come back to a revision
// and reason it had before, when it recovers or is rolled back.
func Normalize(fe *Event, now time.Time) (*model.Event, normalize.Facts, Report) {
	obj := fe.InvolvedObject
	var changes []Change
	if obj.Kind == "Kustomization" && fe.Reason == "Progressing" {
		changes = changesIn(fe.Message)
	}
	if noOutcome[fe.Reason] && len(changes) == 0 {
		return nil, normalize.Facts{}, Report{}
	}
	status := model.StatusUnknown
	switch {
	case len(changes) > 0:
		status = model.StatusStarted
	case fe.Severity == "info":
		status = model.StatusSucceeded
	case fe.Severity == "error":
		status = model.StatusFailed
	}

	cluster := fe.Metadata["cluster"] // Alert eventMetadata; "" when unset
	ts := fe.Timestamp
	if ts.IsZero() {
		ts = now
	}
	ev := &model.Event{
		ID:         model.NewID(),
		TS:         ts.UTC(),
		IngestedAt: now.UTC(),
		Source:     model.SourceFlux,
		Kind:       model.KindDeploy,
		Status:     status,
		Cluster:    cluster,
		Namespace:  obj.Namespace,
		Actor:      "flux",
	}
	prefix := fmt.Sprintf("%s %s/%s: ", obj.Kind, obj.Namespace, obj.Name)
	ev.Title = prefix + fe.Reason

	revision := fe.Metadata["revision"]
	payload := map[string]any{"message": fe.Message, "revision": revision}
	if origin := fe.Metadata["originRevision"]; origin != "" {
		payload["originRevision"] = origin
	}
	chart := fe.chartCommit()
	if chart != "" {
		payload["chart_commit"] = chart
	}
	preview := fe.annotated("change_request", changeRequest)
	if preview != "" {
		payload["change_request"] = preview
		ev.URL = fe.annotated("preview-url", webAddress)
		ev.Actor = cmp.Or(fe.Metadata["author"], ev.Actor)
	}
	if len(changes) > 0 {
		delete(payload, "message") // which lists the same
		payload["changes"] = lines(changes)
		ev.Title = prefix + summary(changes)
	}
	switch commit := fe.commit(); {
	case model.IsFluxSource(obj.Kind):
		ev.Kind = model.KindReconcile // what it fetched isn't anywhere yet
	case obj.Kind == model.FluxImageAutomation:
		// It commits to git and deploys nothing.
		p := pushed.FindStringSubmatch(fe.Message)
		if p == nil {
			ev.Kind = model.KindReconcile // it failed, or there is nothing to update
			break
		}
		ev.Kind = model.KindPush
		revision, ev.Ref = p[1], p[1]
		ev.Title = "Image automation pushed " + ev.Ref
		if bumps := bumpsIn(p[2]); len(bumps) > 0 {
			payload["image_bumps"] = bumps
			ev.Title += fmt.Sprintf(": %s -> %s", bumps[0].Old, bumps[0].New)
			if n := len(bumps) - 1; n > 0 {
				ev.Title += fmt.Sprintf(" and %d more", n)
			}
		}
	case commit != "" && obj.Kind != "HelmRelease":
		ev.Ref = commit
	case revision != "":
		ev.Ref = commit
		// e.g. Helm chart version "6.14.0" — an artifact version, not a sha.
		ev.Artifact = obj.Name + "@" + revision
		if chart != "" { // the number after it counts something else in every cluster
			version, _, _ := strings.Cut(ev.Artifact, "+")
			ev.Artifact = version + "+" + chart
		}
	}
	state := revision
	if commit := fe.annotated("commit", bareCommit); commit != "" {
		payload["commit"] = commit
		state += "+" + commit // the same manifests or chart, but another version of the application
	}
	ev.Payload = mustPayload(payload)

	object := Key(cluster, obj.Kind, obj.Namespace, obj.Name)
	report := Report{Object: object, Same: object + state + ":", Changes: changes, kustomization: obj.Kind == "Kustomization", name: obj.Namespace + "/" + obj.Name, idle: ev.Kind == model.KindReconcile, prefix: prefix}
	if took, ok := finished(fe.Message); ok && report.kustomization && status == model.StatusSucceeded {
		report.Began = ev.TS.Add(-took)
	}
	if obj.Kind == "HelmRelease" && drift[fe.Reason] {
		drifted(fe, ev, &report)
	}
	ev.DedupKey = report.Same + fe.Reason
	switch {
	case obj.Kind == "HelmRelease" && strings.HasPrefix(fe.Reason, "Uninstall"):
		ev.Kind = model.KindRemoval
		ev.URL = "" // nothing is there any more
	case obj.Kind == "HelmRelease" && strings.HasPrefix(fe.Reason, "Rollback"):
		ev.Kind = model.KindRollback
	case obj.Kind == "Kustomization" && obj.UID != "":
		// A last "Reconciliation finished" follows. Whatever has another uid is new.
		report.Gone = fe.goneKey()
		if fe.deleted() {
			ev.Kind = model.KindRemoval
			ev.Title, ev.URL = prefix+"Deleted", ""
			ev.DedupKey = report.Gone
		}
	}
	if fe.Reason == notReady {
		ev.Kind = model.KindReconcile
		report.Blocked = &model.Blocked{Cluster: cluster, Object: obj.Kind + "/" + obj.Namespace + "/" + obj.Name}
		if !strings.HasPrefix(fe.Message, lookAgain) {
			report.Blocked.Reason = normalize.Redact(fe.Message)
		}
	}
	if !fe.Timestamp.IsZero() {
		ev.DedupKey += ":" + fe.Timestamp.UTC().Format(time.RFC3339)
	}
	if obj.Kind == "HelmRelease" && helmAction.MatchString(fe.Reason) {
		report.Action = fe.Reason
		if fe.Reason == "InstallSucceeded" || fe.Reason == "UpgradeSucceeded" {
			report.Frees = normalize.Redact("dependency '" + obj.Namespace + "/" + obj.Name + "' is not ready")
		}
	}
	facts := normalize.Facts{
		Source:     "flux",
		Cluster:    cluster,
		ObjectKind: obj.Kind,
		ObjectName: obj.Name,
		Namespace:  obj.Namespace,
		Reason:     fe.Reason,

		ChangeRequest: preview,
		Branch:        fe.Metadata["branch"],
	}
	return ev, facts, report
}

// pushed matches what image-automation-controller says about a commit it made. The
// commit's own message follows, which spec.git.commit.messageTemplate decides on.
var pushed = regexp.MustCompile(`(?s)^pushed commit '([0-9a-f]{7,40})' to branch '[^']*'\n?(.*)`)

// change matches a line of the commit message as in the examples of Flux's
// documentation: "- {{ .OldValue }} -> {{ .NewValue }}".
var change = regexp.MustCompile(`(?m)^\s*(?:- )?(\S+) -> (\S+)\s*$`)

// bumpsIn finds the image tags that a commit message says were replaced.
func bumpsIn(message string) []model.ImageBump {
	var out []model.ImageBump
	for _, m := range change.FindAllStringSubmatch(message, -1) {
		before, after := tagOf(m[1]), tagOf(m[2])
		if before != "" && after != "" {
			out = append(out, model.ImageBump{Old: before, New: after})
		}
	}
	return out
}

// tagOf returns the tag of an image, or the text itself when it is only a tag.
func tagOf(image string) string {
	name := image[strings.LastIndex(image, "/")+1:]
	if _, tag, ok := strings.Cut(name, ":"); ok {
		return tag
	}
	if name != image {
		return "" // an image without a tag
	}
	return image
}

func mustPayload(payload map[string]any) string {
	b, err := json.Marshal(payload)
	if err != nil {
		return "" // strings cannot fail; belt and braces
	}
	return string(b)
}

// Suppressor drops what repeats the last thing it heard about the same key within a
// window: notification-controller re-emits on every reconcile, which would hammer
// the write path with no-ops. The ledger recognizes repeats, too — this is load
// shedding, not correctness.
type Suppressor struct {
	mu     sync.Mutex
	window time.Duration
	seen   map[string]sighting
}

type sighting struct {
	state string
	at    time.Time
}

// NewSuppressor builds a suppressor; window <= 0 disables suppression.
func NewSuppressor(window time.Duration) *Suppressor {
	return &Suppressor{window: window, seen: map[string]sighting{}}
}

// Suppress reports whether key was last seen in the same state and within the
// window, recording it otherwise. Evicts stale entries opportunistically to bound
// memory.
func (s *Suppressor) Suppress(key, state string, now time.Time) bool {
	if s.window <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if last, ok := s.seen[key]; ok && last.state == state && now.Sub(last.at) < s.window {
		return true
	}
	// Opportunistic eviction keeps the map bounded across long uptimes.
	if len(s.seen) > 4096 {
		for k, v := range s.seen {
			if now.Sub(v.at) >= s.window {
				delete(s.seen, k)
			}
		}
	}
	s.seen[key] = sighting{state, now}
	return false
}

// Forget lets the next event with key through, for one that wasn't stored after
// all.
func (s *Suppressor) Forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.seen, key)
}

// ForgetObject lets the next event about an object such as "Kustomization/shop/api"
// through, on every cluster.
func (s *Suppressor) ForgetObject(object string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.seen {
		if about(key, object) {
			delete(s.seen, key)
		}
	}
}
