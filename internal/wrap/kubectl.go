package wrap

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
)

// kubectlCommand is a command line of kubectl, taken apart.
type kubectlCommand struct {
	words      []string // the command, objects and images
	connection []string // the flags that say which cluster it is about, and who asks
	namespace  string
	onlyTries  bool
}

var (
	// kubectlSwitches are the flags that take no value, or only after a "=".
	kubectlSwitches = []string{
		"all", "allow-missing-template-keys", "dry-run", "local", "record", "R", "recursive", "show-managed-fields",
		"disable-compression", "insecure-skip-tls-verify", "match-server-version", "warnings-as-errors", "h", "help",
	}
	// kubectlOwn are the flags of set image and rollout undo themselves. All others go
	// for every command.
	kubectlOwn = []string{
		"all", "allow-missing-template-keys", "dry-run", "field-manager", "f", "filename", "k", "kustomize", "local",
		"o", "output", "record", "R", "recursive", "l", "selector", "show-managed-fields", "template", "to-revision",
	}
	// passing are the types of objects that others replace: what is changed there doesn't last.
	passing = regexp.MustCompile(`^(?:po|pods?|rs|replicasets?)(?:[./]|$)`)
)

func parseKubectl(args []string) kubectlCommand {
	var c kubectlCommand
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			c.words = append(c.words, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") {
			c.words = append(c.words, a)
			continue
		}
		name, value, given := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "--") && len(name) > 1 { // -nshop
			name, value, given = a[1:2], a[2:], true
		}
		flag := args[i : i+1]
		if !given && !slices.Contains(kubectlSwitches, name) && i+1 < len(args) {
			i++
			flag, value = args[i-1:i+1], args[i]
		}
		switch name {
		case "n", "namespace":
			c.namespace = value
		case "dry-run":
			c.onlyTries = value != "none"
		case "local":
			c.onlyTries = value != "false"
		}
		if !slices.Contains(kubectlOwn, name) {
			c.connection = append(c.connection, flag...)
		}
	}
	return c
}

// does reports whether the command is this one.
func (c kubectlCommand) does(what ...string) bool {
	return len(c.words) >= len(what) && slices.Equal(c.words[:len(what)], what)
}

// targets are the words that name objects, such as "deploy/api" or "deploy api web", the
// names among them, and the images that containers get.
func (c kubectlCommand) targets() (objects, names, images []string) {
	for _, w := range c.words[2:] {
		if _, image, ok := strings.Cut(w, "="); ok {
			images = append(images, image)
		} else {
			objects = append(objects, w)
		}
	}
	names = objects
	if len(names) > 0 && !strings.Contains(names[0], "/") {
		names = names[1:]
	}
	return objects, namesOf(names), images
}

// namesOf returns the names of objects such as "deployment.apps/api", each once.
func namesOf(objects []string) []string {
	var out []string
	for _, o := range objects {
		if name := o[strings.LastIndex(o, "/")+1:]; !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// sniffKubectl recognizes the commands that bring another version. All others are changes
// by hand.
func sniffKubectl(args []string) Sniffed {
	s := Sniffed{Source: string(model.SourceKubectl), Kind: string(model.KindManual)}
	c := parseKubectl(args[1:])
	deploys, undoes := c.does("set", "image"), c.does("rollout", "undo")
	if !deploys && !undoes || c.onlyTries {
		return s
	}
	objects, names, images := c.targets()
	if len(objects) > 0 && slices.ContainsFunc(strings.Split(objects[0], ","), passing.MatchString) {
		return s
	}
	s.Kind, s.Namespace = string(model.KindDeploy), c.namespace
	if undoes {
		s.Kind = string(model.KindRollback)
	}
	if len(names) == 1 {
		s.Service = names[0]
	}
	s.Artifact = ownImage(images, []string{s.Service}, "")
	return s
}

// kubectlLog gathers what kubectl says that it did.
type kubectlLog struct {
	mu      sync.Mutex // stdout and stderr are read at the same time
	changed []string   // objects, such as "deployment.apps/api"
	other   bool       // it wrote something else, as with -o yaml
	failed  string     // the first error
}

var (
	kubectlChanged = regexp.MustCompile(`^([a-z][a-z0-9.-]*/[a-z0-9.-]+)(?: image updated| rolled back)?$`)
	kubectlSkipped = regexp.MustCompile(`^\S+ skipped rollback \(`)
	kubectlError   = regexp.MustCompile(`^(?:error: (.+)|(Error from server.+|The connection to the server .+|Unable to connect .+))$`)
)

func (l *kubectlLog) read(line string, stdout bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !stdout {
		if m := kubectlError.FindStringSubmatch(line); m != nil && l.failed == "" {
			l.failed = m[1] + m[2]
		}
		return
	}
	if m := kubectlChanged.FindStringSubmatch(line); m != nil {
		l.changed = append(l.changed, m[1])
	} else if strings.TrimSpace(line) != "" && !kubectlSkipped.MatchString(line) {
		l.other = true
	}
}

// workload is an object that runs containers.
type workload struct {
	name, namespace string
	images          []string
	keeper          keeper
}

// workloadsIn finds the workloads in what kubectl answers. That has their settings, too,
// which can be secret, so only the names of images are kept, and of what manages them.
func workloadsIn(answer []byte) []workload {
	type object struct {
		Metadata struct {
			Name        string            `json:"name"`
			Namespace   string            `json:"namespace"`
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(answer, &list) != nil {
		return nil
	}
	if list.Items == nil {
		list.Items = []json.RawMessage{answer}
	}
	var out []workload
	for _, item := range list.Items {
		var o object
		if json.Unmarshal(item, &o) != nil || o.Metadata.Name == "" {
			continue
		}
		one := workload{
			name: o.Metadata.Name, namespace: o.Metadata.Namespace,
			images: imagesIn(bytes.TrimSpace(item)), keeper: keeperOf(o.Metadata.Labels, o.Metadata.Annotations),
		}
		if i := slices.IndexFunc(out, func(w workload) bool { return w.name == one.name }); i >= 0 {
			out[i].add(one)
		} else {
			out = append(out, one)
		}
	}
	return out
}

// add makes one of two workloads that belong to the same service.
func (w *workload) add(other workload) {
	for _, image := range other.images {
		if !slices.Contains(w.images, image) {
			w.images = append(w.images, image)
		}
	}
	if other.keeper != w.keeper {
		w.keeper = keeper{}
	}
}

// version is the image that stands for a workload. Like kubectl, it takes the first
// container for the main one if nothing else tells.
func (w workload) version(service string) string {
	if image := ownImage(w.images, []string{service, w.name}, ""); image != "" || len(w.images) == 0 {
		return image
	}
	return w.images[0]
}

// addWorkloads completes the report on a command of kubectl with what it changed, and asks
// which images run there now: a rollback doesn't say. When it changed several objects, the
// others get reports of their own, unless they are known to be one service. The notes are for
// whoever runs the command.
func (l *kubectlLog) addWorkloads(ctx context.Context, req *generic.Request, args []string, service string) (others []generic.Request, notes []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case req.Status != string(model.StatusSucceeded):
		if l.failed != "" {
			req.Details["message"] = l.failed
		}
		return nil, nil
	case len(l.changed) == 0 && !l.other:
		req.Title, req.Kind = req.Title+": nothing changed", string(model.KindReconcile)
		return nil, nil
	}

	c := parseKubectl(args[1:])
	objects, names, _ := c.targets()
	if len(l.changed) > 0 {
		objects, names = l.changed, namesOf(l.changed)
	}
	if len(names) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	found := workloadsIn(ask(ctx, args[0], slices.Concat([]string{"get"}, objects, c.connection, []string{"-o", "json"})...))
	if len(found) == 0 {
		for _, name := range names {
			found = append(found, workload{name: name})
		}
	}
	notes = askKeepers(ctx, args[0], c.connection, found)
	if service != "" && len(found) > 1 {
		all := found[0]
		all.name = service
		for _, w := range found[1:] {
			all.add(w)
		}
		found = []workload{all}
	}
	for i, w := range slices.Backward(found) {
		r := *req
		r.Service, r.Namespace = cmp.Or(service, w.name), cmp.Or(w.namespace, req.Namespace)
		r.Artifact, r.Artifacts = cmp.Or(w.version(r.Service), req.Artifact), w.images
		if k := w.keeper.String(); k != "" {
			r.Details = maps.Clone(req.Details)
			r.Details["managed_by"] = k
		}
		if i > 0 {
			r.DedupKey += "/" + w.name
			others = append(others, r)
			continue
		}
		*req = r
	}
	return others, notes
}
