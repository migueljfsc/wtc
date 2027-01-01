package normalize

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/migueljfsc/wtc/internal/model"
)

// Facts is the per-event fact map the rules engine matches against and
// templates render from (SPEC §3). Parsers fill what they know; empty means
// unknown.
type Facts struct {
	Source     string `json:"source,omitempty"`
	Repo       string `json:"repo,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Event      string `json:"event,omitempty"`
	Workflow   string `json:"workflow,omitempty"` // CI workflow name — the service signal in monorepos
	Actor      string `json:"actor,omitempty"`
	Cluster    string `json:"cluster,omitempty"`
	ObjectKind string `json:"object_kind,omitempty"`
	ObjectName string `json:"object_name,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Labels are those of an alert, for the templates of rules: {{ .Labels.env }}.
	Labels map[string]string `json:"labels,omitempty"`
	// ChangeRequest is the number of the pull request that a preview is made of.
	ChangeRequest string `json:"change_request,omitempty"`
	// Environment is what GitHub calls the place that a workflow deploys to.
	Environment string `json:"environment,omitempty"`
	// ArgoCD facts. Argo can't emit its own destination cluster identity (its
	// "cluster" is a server URL, never an env), so cluster above is "" unless an
	// Argo-per-env install sets a static label in its notification template.
	// Env inference for argocd runs off EnvLabel/Namespace/ObjectName; a
	// cluster→env rule is opt-in, never automatic cluster=env.
	Project    string `json:"project,omitempty"`
	DestServer string `json:"dest_server,omitempty"`
	SourcePath string `json:"source_path,omitempty"`
	EnvLabel   string `json:"env_label,omitempty"` // the Application's `env` label; "" when absent
	// OtherBranch is set for what was merged or pushed to one that isn't the default branch.
	OtherBranch bool `json:"other_branch,omitempty"`
	// Parents are the commits before a pushed one, which tell what else a version holds.
	Parents []string `json:"parents,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	// PathsTruncated marks an unknown/truncated changed-file list (GitHub
	// caps push payloads; list APIs omit files). Path-based rules are then
	// SKIPPED — never treated as "no match".
	PathsTruncated bool `json:"paths_truncated,omitempty"`
	// FilesRead is set once what was done to the files is known as well, so that no other
	// image version was set than those in ImageBumps. A webhook only names the files.
	FilesRead bool `json:"files_read,omitempty"`
	// ImageBumps are the image versions that the changed files set, as they say it: env
	// and service only where a file names them itself, because it holds several. That goes
	// before what rules say.
	ImageBumps []model.ImageBump `json:"image_bumps,omitempty"`
}

// EventFacts pairs a normalized event with its facts. Every parser returns these,
// so webhooks and pollers run through the same rules and storage.
type EventFacts struct {
	Event *model.Event
	Facts Facts
}

// RuleMatch selects events. Empty fields are unconstrained; strings support
// * and ** globs; Paths matches when ANY changed path matches ANY pattern.
type RuleMatch struct {
	Source     string `yaml:"source" json:"source,omitempty"`
	Repo       string `yaml:"repo" json:"repo,omitempty"`
	Branch     string `yaml:"branch" json:"branch,omitempty"`
	Event      string `yaml:"event" json:"event,omitempty"`
	Workflow   string `yaml:"workflow" json:"workflow,omitempty"`
	Cluster    string `yaml:"cluster" json:"cluster,omitempty"`
	ObjectKind string `yaml:"object_kind" json:"object_kind,omitempty"`
	ObjectName string `yaml:"object_name" json:"object_name,omitempty"`
	Namespace  string `yaml:"namespace" json:"namespace,omitempty"`
	// ChangeRequest makes it a rule for previews, which goes before the others.
	ChangeRequest string `yaml:"change_request" json:"change_request,omitempty"`
	// Environment makes it a rule for the deployments of GitHub, which count only with one.
	Environment string   `yaml:"environment" json:"environment,omitempty"`
	Paths       []string `yaml:"paths" json:"paths,omitempty"`
}

// RuleSet holds the fields a rule may set. Values are Go templates over the
// fact map with funcs trimPrefix, trimSuffix, lower, regexReplace.
type RuleSet struct {
	Env       string `yaml:"env" json:"env,omitempty"`
	Cluster   string `yaml:"cluster" json:"cluster,omitempty"`
	Namespace string `yaml:"namespace" json:"namespace,omitempty"`
	Service   string `yaml:"service" json:"service,omitempty"`
	Kind      string `yaml:"kind" json:"kind,omitempty"`
	Actor     string `yaml:"actor" json:"actor,omitempty"`
}

type compiledRule struct {
	match RuleMatch
	globs struct {
		source, repo, branch, event, workflow, cluster *regexp.Regexp
		objectKind, objectName, namespace, preview     *regexp.Regexp
		environment                                    *regexp.Regexp
		paths                                          []*regexp.Regexp
	}
	set map[string]*template.Template // field name → value template
}

// Engine evaluates ordered rules: every rule is tried (no short-circuit); a
// matching rule fills only fields still unset (first-writer-wins per field).
type Engine struct {
	rules  []compiledRule
	byPath bool // some rule looks at the changed files
	owner  OwnerResolver
}

// OwnerResolver maps (service, repo) to an owning team. Set via WithOwnerResolver;
// nil leaves owner unset (no catalog configured).
type OwnerResolver func(service, repo string) string

// EngineOption configures a new Engine.
type EngineOption func(*Engine)

// WithOwnerResolver stamps each event's owner from the service catalog after
// service inference. A nil resolver is a no-op.
func WithOwnerResolver(fn OwnerResolver) EngineOption {
	return func(e *Engine) { e.owner = fn }
}

var tmplFuncs = template.FuncMap{
	"trimPrefix": strings.TrimPrefix,
	"trimSuffix": strings.TrimSuffix,
	"lower":      strings.ToLower,
	"regexReplace": func(s, pattern, repl string) (string, error) {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return "", fmt.Errorf("regexReplace: %w", err)
		}
		return re.ReplaceAllString(s, repl), nil
	},
}

// TemplateFuncs returns the funcs available to rules `set:` templates
// (trimPrefix, trimSuffix, lower, regexReplace). Exposed so the mapping-webhook
// engine renders payload→Event templates with the identical func set —
// one documented template vocabulary across the two config surfaces.
func TemplateFuncs() template.FuncMap {
	fm := template.FuncMap{}
	for k, v := range tmplFuncs {
		fm[k] = v
	}
	return fm
}

// NewEngine compiles globs and templates up front so config errors surface at
// startup, not per event. Options attach cross-cutting resolvers (e.g. the
// service catalog) that survive rule hot-reloads by being re-applied on rebuild.
func NewEngine(rules []Rule, opts ...EngineOption) (*Engine, error) {
	e := &Engine{}
	for i, r := range rules {
		var c compiledRule
		c.match = r.Match

		var err error
		compile := func(dst **regexp.Regexp, pattern string) {
			if err != nil || pattern == "" {
				return
			}
			*dst, err = CompileGlob(pattern)
		}
		compile(&c.globs.source, r.Match.Source)
		compile(&c.globs.repo, r.Match.Repo)
		compile(&c.globs.branch, r.Match.Branch)
		compile(&c.globs.event, r.Match.Event)
		compile(&c.globs.workflow, r.Match.Workflow)
		compile(&c.globs.cluster, r.Match.Cluster)
		compile(&c.globs.objectKind, r.Match.ObjectKind)
		compile(&c.globs.objectName, r.Match.ObjectName)
		compile(&c.globs.namespace, r.Match.Namespace)
		compile(&c.globs.preview, r.Match.ChangeRequest)
		compile(&c.globs.environment, r.Match.Environment)
		if c.globs.environment != nil {
			c.globs.environment, err = regexp.Compile("(?i)" + c.globs.environment.String()) // GitHub ignores the case
		}
		for _, p := range r.Match.Paths {
			if err != nil {
				break
			}
			var re *regexp.Regexp
			if re, err = CompileGlob(p); err == nil {
				c.globs.paths = append(c.globs.paths, re)
				e.byPath = true
			}
		}
		if err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}

		c.set = map[string]*template.Template{}
		for field, value := range map[string]string{
			"env": r.Set.Env, "cluster": r.Set.Cluster, "namespace": r.Set.Namespace,
			"service": r.Set.Service, "kind": r.Set.Kind, "actor": r.Set.Actor,
		} {
			if value == "" {
				continue
			}
			tmpl, err := template.New(field).Option("missingkey=zero").Funcs(tmplFuncs).Parse(value)
			if err != nil {
				return nil, fmt.Errorf("rules[%d].set.%s: %w", i, field, err)
			}
			c.set[field] = tmpl
		}
		e.rules = append(e.rules, c)
	}
	for _, opt := range opts {
		opt(e)
	}
	return e, nil
}

// Apply runs the rules over ev, filling unset fields, then redacts. Env stays
// "" when nothing matched — surfaced by doctor, never guessed.
// It also records on ev.Facts what the rules went by, for Relabel and `wtc explain`.
// After an error the event is as good as the rules could make it.
func (e *Engine) Apply(ev *model.Event, f Facts) error {
	r, before := factsRecord{Facts: f, Preset: presetFields(ev)}, *ev
	err := e.label(ev, &r)
	r.Filled = filled(before, *ev)
	ev.Facts = r.String()
	RedactEvent(ev)
	return err
}

// label fills everything about an event that follows from the rules.
func (e *Engine) label(ev *model.Event, r *factsRecord) error {
	before, f := *ev, r.Facts
	takeNamed(ev, f)
	err := e.Infer(ev, f)
	// repo is a raw source-side fact (owner/name), not an inference — persist it
	// verbatim as the facet dimension. Rules never set it; flux leaves it empty
	// (its payloads name no repo). A normalizer that already set repo wins —
	// argocd does, reducing its clone URL to the same owner/name slug.
	if ev.Repo == "" {
		ev.Repo = f.Repo
	}
	// Owner is derived from the now-final service (repo is the fallback, e.g.
	// CODEOWNERS). Left "" when no catalog match — surfaced by doctor, never
	// guessed. A normalizer that already set owner wins.
	if ev.Owner == "" && e.owner != nil {
		ev.Owner = e.owner(ev.Service, ev.Repo)
	}
	var placesErr error
	r.Placed, placesErr = e.setPlaces(ev, before, f)
	return errors.Join(err, placesErr, e.placeImages(ev, before, f))
}

// takeNamed gives an event the first place that one of its files names, and lists the
// fields that this sets.
func takeNamed(ev *model.Event, f Facts) (fields []string) {
	named := f.named()
	for _, path := range f.Paths {
		if len(named[path]) == 0 {
			continue
		}
		p := named[path][0]
		for field, value := range map[string]string{"env": p.Env, "service": p.Service} {
			if value != "" && fieldEmpty(ev, field) {
				setField(ev, field, value)
				fields = append(fields, field)
			}
		}
		break
	}
	return fields
}

// setPlaces asks the rules about every changed file by itself: a change can touch
// several environments and services, of which the event's own fields name one each.
// before is the event as it was when the rules started. placed is true when there are no
// files but those of these environments.
func (e *Engine) setPlaces(ev *model.Event, before model.Event, f Facts) (placed bool, err error) {
	named := f.named()
	if !e.byPath && len(named) == 0 {
		return false, nil
	}
	var found []model.Place
	var failed error
	facts := f
	facts.PathsTruncated = false // this one file is known
	some, others := false, f.PathsTruncated
	infer := func(at model.Event) (env string) {
		if err := e.Infer(&at, facts); err != nil {
			failed = err
			return ""
		}
		p := at.Place()
		if p.Env == "" && p.Cluster == "" && p.Service == "" || slices.ContainsFunc(found, p.Within) {
			return p.Env
		}
		if p.Owner == "" && e.owner != nil {
			p.Owner = e.owner(p.Service, ev.Repo)
		}
		// A base belongs to the overlays next to it.
		found = append(slices.DeleteFunc(found, func(q model.Place) bool { return q.Within(p) }), p)
		return p.Env
	}
	for _, file := range f.Paths {
		facts.Paths = []string{file}
		switch {
		case len(named[file]) > 0:
			others = true // it holds several, and can change more than it names
		case infer(before) != "":
			some = true
		case path.Ext(file) != ".md":
			others = true
		}
		for _, p := range named[file] {
			at := before
			at.Env, at.Service = cmp.Or(p.Env, at.Env), cmp.Or(p.Service, at.Service)
			infer(at)
		}
	}
	if len(found) > 1 || len(found) == 1 && !found[0].Within(ev.Place()) {
		ev.Places = found
	}
	return some && !others && failed == nil, failed
}

// Infer only runs the rules over ev, filling unset fields.
func (e *Engine) Infer(ev *model.Event, f Facts) error {
	return e.infer(ev, f, func(string, int) {})
}

// These stand for the index of a rule when none set the field.
const (
	byChangeRequest = -1 - iota
	byLabel
)

// infer reports which rule filled which field.
//
// A preview runs in the cluster of an environment that lasts, or even in one of its
// namespaces, and the rule for that would take it for one of its deploys. So it gets an
// environment of its own, unless a rule for previews names another.
//
// An alert is about the service that its workload is called after, unless a rule knows better.
func (e *Engine) infer(ev *model.Event, f Facts, filled func(field string, rule int)) error {
	if f.ChangeRequest != "" {
		if err := e.run(ev, f, filled, true); err != nil {
			return err
		}
		if ev.Env == "" {
			ev.Env = "pr-" + f.ChangeRequest
			filled("env", byChangeRequest)
		}
	}
	if err := e.run(ev, f, filled, false); err != nil {
		return err
	}
	if ev.Service == "" && f.ObjectName != "" && f.Source == string(model.SourceAlertmanager) {
		ev.Service = f.ObjectName
		filled("service", byLabel)
	}
	return nil
}

func (e *Engine) run(ev *model.Event, f Facts, filled func(field string, rule int), previewsOnly bool) error {
	for i := range e.rules {
		r := &e.rules[i]
		if previewsOnly && r.globs.preview == nil || !r.matches(f) {
			continue
		}
		for field, tmpl := range r.set {
			if !fieldEmpty(ev, field) {
				continue // first-writer-wins
			}
			var b strings.Builder
			if err := tmpl.Execute(&b, f); err != nil {
				return fmt.Errorf("rule %d set %s: %w", i, field, err)
			}
			setField(ev, field, b.String())
			if b.Len() > 0 {
				filled(field, i)
			}
		}
	}
	return nil
}

func (r *compiledRule) matches(f Facts) bool {
	check := func(re *regexp.Regexp, val string) bool { return re == nil || re.MatchString(val) }
	if !check(r.globs.source, f.Source) || !check(r.globs.repo, f.Repo) ||
		!check(r.globs.branch, f.Branch) || !check(r.globs.event, f.Event) ||
		!check(r.globs.workflow, f.Workflow) ||
		!check(r.globs.cluster, f.Cluster) || !check(r.globs.objectKind, f.ObjectKind) ||
		!check(r.globs.objectName, f.ObjectName) || !check(r.globs.namespace, f.Namespace) {
		return false
	}
	if r.globs.preview != nil && (f.ChangeRequest == "" || !r.globs.preview.MatchString(f.ChangeRequest)) {
		return false // "*" is any preview, not anything
	}
	if r.globs.environment != nil && (f.Environment == "" || !r.globs.environment.MatchString(f.Environment)) {
		return false
	}
	if len(r.globs.paths) > 0 {
		if f.PathsTruncated {
			return false // unknown file list: skip, don't misroute
		}
		return slices.ContainsFunc(r.globs.paths, func(re *regexp.Regexp) bool {
			return slices.ContainsFunc(f.Paths, re.MatchString)
		})
	}
	return true
}

// Environments lists what the rules name of the GitHub environments of a repo, sorted.
func (e *Engine) Environments(repo string) []string {
	var out []string
	for _, r := range e.rules {
		if name := r.match.Environment; name != "" && (r.globs.repo == nil || r.globs.repo.MatchString(repo)) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Deploys reports whether a deployment of GitHub is a deploy. Workflows create one for
// every job with an environment, even if that only holds the token to publish a package,
// so a rule has to name it.
func (e *Engine) Deploys(f Facts) bool {
	return slices.ContainsFunc(e.rules, func(r compiledRule) bool { return r.globs.environment != nil && r.matches(f) })
}

// CouldDeploy is Deploys while the workflow may not be known yet.
func (e *Engine) CouldDeploy(f Facts) bool {
	return slices.ContainsFunc(e.rules, func(r compiledRule) bool {
		if f.Workflow == "" {
			r.globs.workflow = nil
		}
		return r.globs.environment != nil && r.matches(f)
	})
}

func fieldEmpty(ev *model.Event, field string) bool {
	switch field {
	case "env":
		return ev.Env == ""
	case "cluster":
		return ev.Cluster == ""
	case "namespace":
		return ev.Namespace == ""
	case "service":
		return ev.Service == ""
	case "kind":
		return ev.Kind == ""
	case "actor":
		return ev.Actor == ""
	}
	return false
}

func setField(ev *model.Event, field, value string) {
	switch field {
	case "env":
		ev.Env = value
	case "cluster":
		ev.Cluster = value
	case "namespace":
		ev.Namespace = value
	case "service":
		ev.Service = value
	case "owner":
		ev.Owner = value
	case "kind":
		if value == "" || model.ValidKind(model.Kind(value)) {
			ev.Kind = model.Kind(value)
		}
	case "actor":
		ev.Actor = value
	}
}

// CompileGlob turns a glob with * (one path segment) and ** (any depth) into
// an anchored regexp; everything else is literal. Exported so the
// poller repo/project scope shares ONE glob dialect with the rules engine.
func CompileGlob(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++ // consume second *
		case pattern[i] == '*':
			b.WriteString("[^/]*")
		default:
			// Slice, never string(pattern[i]): that converts the BYTE to a rune
			// and re-encodes it, mangling every multi-byte UTF-8 sequence.
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("glob %q: %w", pattern, err)
	}
	return re, nil
}
