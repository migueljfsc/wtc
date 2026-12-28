package wrap

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/migueljfsc/wtc/internal/ingest/generic"
	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
)

// helmTimeout bounds what Helm is asked after a command, so that a cluster that is gone
// can't hold up the operation.
const helmTimeout = 10 * time.Second

// sniffHelm finds the release and what is known of its version before the command runs.
func sniffHelm(args []string) (s Sniffed, ok bool) {
	sub, rest := firstNonFlag(args[1:])
	release, others := firstNonFlag(rest)
	next, _ := firstNonFlag(others)
	s = Sniffed{Source: "helm", Service: release, Namespace: helmNamespace(args)}
	switch sub {
	case "upgrade", "install":
		s.Kind = string(model.KindDeploy)
		if next == "" { // helm install ./chart --generate-name
			s.Service, next = "", release
		}
		s.Artifact = next
		if version := flagValue(args, "--version"); version != "" {
			s.Artifact = next[strings.LastIndex(next, "/")+1:] + "@" + version
		}
		repository := ""
		for _, set := range append(flagValues(args, "--set"), flagValues(args, "--set-string")...) {
			for _, kv := range strings.Split(set, ",") {
				if v, ok := strings.CutPrefix(kv, "image.tag="); ok {
					s.ImageTag = v
				} else if v, ok := strings.CutPrefix(kv, "image.repository="); ok {
					repository = v
				}
			}
		}
		if image := cmp.Or(repository, s.Service); s.ImageTag != "" && image != "" {
			s.Artifact = image + ":" + s.ImageTag
		}
	case "rollback":
		s.Kind = string(model.KindRollback)
	case "uninstall", "delete", "del", "un":
		s.Kind = string(model.KindRemoval)
		if next != "" {
			s.Service = "" // more than one
		}
	default:
		return Sniffed{}, false
	}
	return s, !dryRun(args)
}

// dryRun reports whether Helm only tries.
func dryRun(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		how, ok := strings.CutPrefix(a, "--dry-run")
		return ok && how != "=none" && how != "=false"
	})
}

func helmNamespace(args []string) string {
	if ns := flagValue(args, "-n", "--namespace"); ns != "" {
		return ns
	}
	for _, a := range args {
		if ns, ok := strings.CutPrefix(a, "-n"); ok {
			return ns
		}
	}
	return ""
}

// helmConnection keeps the flags that say which cluster and namespace a command is about.
func helmConnection(args []string) []string {
	var out []string
	for i, a := range args {
		if !strings.HasPrefix(a, "--kube") && !strings.HasPrefix(a, "--namespace") && (!strings.HasPrefix(a, "-n") || strings.HasPrefix(a, "--")) {
			continue
		}
		out = append(out, a)
		if !strings.Contains(a, "=") && isFlagWithValue(a) && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

// helmRevision is a version of a release, as in its history.
type helmRevision struct {
	Revision    int       `json:"revision"`
	Updated     time.Time `json:"updated"`
	Status      string    `json:"status"`
	Chart       string    `json:"chart"`
	Description string    `json:"description"` // why it failed, if it did
}

// addRelease asks Helm which images and chart a command brought, for the report on it.
// Neither the values nor the chart's own version need to say. Of the manifests, which can
// hold secrets, only the names of images are kept.
func addRelease(ctx context.Context, req *generic.Request, args []string, s Sniffed, start time.Time) {
	if s.Source != "helm" || s.Service == "" || s.Kind == string(model.KindRemoval) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, helmTimeout)
	defer cancel()
	ask := func(query ...string) []byte {
		cmd := exec.CommandContext(ctx, args[0], append(query, helmConnection(args)...)...) //nolint:gosec // the command that was just run
		cmd.WaitDelay = time.Second
		out, err := cmd.Output()
		if err != nil {
			return nil // it may not be allowed to look, or have no access any more
		}
		return out
	}

	worked := req.Status == string(model.StatusSucceeded)
	r := revisionOf(ask("history", s.Service, "--max", "2", "-o", "json"), start, worked)
	if r.Revision == 0 {
		return
	}
	req.Details["revision"] = r.Revision
	if !worked && r.Description != "" {
		req.Details["message"] = r.Description
	}
	chart := r.Chart
	name := chart
	if m := chartVersion.FindStringSubmatch(chart); m != nil {
		name, chart = m[1], m[1]+"@"+m[2]
	}
	if chart != "" {
		req.Details["chart"], req.Artifact = chart, chart
	}
	req.Artifacts = imagesIn(ask("get", "manifest", s.Service, "--revision", strconv.Itoa(r.Revision)))
	switch image := ownImage(req.Artifacts, []string{req.Service, s.Service, name}, s.ImageTag); {
	case image != "":
		req.Artifact = image
	case len(req.Artifacts) == 0 && s.ImageTag != "":
		req.Artifact = s.Artifact
	}
}

// chartVersion takes "ingress-nginx-4.11.3" apart.
var chartVersion = regexp.MustCompile(`^(.+?)-(v?[0-9]+\.[0-9]+\.[0-9]+.*)$`)

// revisionOf finds the revision that a command made in the history of its release. When a
// failed upgrade was rolled back at once, that is the one before the latest.
func revisionOf(history []byte, start time.Time, worked bool) helmRevision {
	var revisions []helmRevision
	if json.Unmarshal(history, &revisions) != nil {
		return helmRevision{}
	}
	want := "failed"
	if worked {
		want = "deployed"
	}
	for _, r := range slices.Backward(revisions) {
		if r.Status == want && !r.Updated.Before(start) {
			return r
		}
	}
	return helmRevision{}
}

// imagesIn lists the images that manifests name, each once.
func imagesIn(manifests []byte) []string {
	var out []string
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if image, ok := n["image"].(string); ok && image != "" && !strings.ContainsAny(image, " \t\n") && !slices.Contains(out, image) {
				out = append(out, image)
			}
			for _, k := range slices.Sorted(maps.Keys(n)) { // containers come before initContainers
				walk(n[k])
			}
		case []any:
			for _, v := range n {
				walk(v)
			}
		}
	}
	docs := yaml.NewDecoder(bytes.NewReader(manifests))
	for {
		var doc map[string]any
		if err := docs.Decode(&doc); errors.Is(err, io.EOF) {
			return out
		} else if err != nil {
			var other *yaml.TypeError
			if errors.As(err, &other) {
				continue // not an object
			}
			return out
		}
		switch doc["kind"] {
		case "Secret", "ConfigMap", "CustomResourceDefinition":
		default:
			walk(doc)
		}
	}
}

// ownImage picks the image that stands for a release: one that has its name, else one that
// was built from a commit. It returns "" when several with other versions could be it.
func ownImage(images, names []string, tag string) string {
	narrow := func(fits func(image string) bool) {
		if some := slices.DeleteFunc(slices.Clone(images), func(i string) bool { return !fits(i) }); len(some) > 0 {
			images = some
		}
	}
	commits, _ := normalize.NewTagResolver(nil) // fails only for patterns
	narrow(func(image string) bool { _, t := splitImage(image); return tag != "" && t == tag })
	narrow(func(image string) bool {
		name, _ := splitImage(image)
		return slices.Contains(names, name[strings.LastIndex(name, "/")+1:])
	})
	narrow(func(image string) bool {
		name, _ := splitImage(image)
		return slices.ContainsFunc(names, func(n string) bool { return n != "" && normalize.ImageFits(name, n, "") })
	})
	narrow(func(image string) bool { return commits.Resolve(image) != "" })
	for i, image := range images {
		_, first := splitImage(images[0])
		if _, version := splitImage(image); i > 0 && version != first {
			return ""
		}
	}
	if len(images) == 0 {
		return ""
	}
	return images[0]
}

// splitImage takes the name of an image and its tag or digest apart.
func splitImage(image string) (name, version string) {
	if name, digest, ok := strings.Cut(image, "@"); ok {
		name, _ = splitImage(name)
		return name, digest
	}
	if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
		return image[:i], image[i+1:]
	}
	return image, ""
}
