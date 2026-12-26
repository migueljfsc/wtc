package main

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store"
)

// What people type, and what to tell them when it doesn't fit.

// parseWhen reads a moment: an age like 2h or 7d, a day, or a full timestamp. Days
// and times without a zone are local.
func parseWhen(s string, now time.Time) (time.Time, error) {
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch strings.ToLower(s) {
	case "today":
		return midnight, nil
	case "yesterday":
		return midnight.AddDate(0, 0, -1), nil
	}
	for _, layout := range []string{time.DateOnly, "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	t, err := model.ParseTimeRef(s, now)
	if err != nil {
		return t, fmt.Errorf("%q is not a time; use 2h, 7d, yesterday, 2026-07-01 or 2026-07-01T15:04:05Z", s)
	}
	return t, nil
}

// setWhen adds the moment given to a flag to the query, unless it is empty.
func setWhen(params url.Values, flag, value string) error {
	if value == "" {
		return nil
	}
	t, err := parseWhen(value, time.Now())
	if err != nil {
		return fmt.Errorf("--%s: %w", flag, err)
	}
	params.Set(flag, model.FormatTS(t))
	return nil
}

// anchorParams reads the argument of around and blast, an event or a moment.
func anchorParams(arg string, window time.Duration) (url.Values, error) {
	params := url.Values{"window": {window.String()}}
	if id := strings.ToUpper(arg); ulidLike.MatchString(id) {
		params.Set("id", id)
		return params, nil
	}
	t, err := parseWhen(arg, time.Now())
	if err != nil {
		return nil, fmt.Errorf("%q is neither an event id nor a time such as 2h or 2026-07-01T15:04:05Z; wtc log --json shows the ids", arg)
	}
	params.Set("ts", model.FormatTS(t))
	return params, nil
}

// needArgs asks for exactly n arguments and shows which.
func needArgs(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) == n {
			return nil
		}
		return fmt.Errorf("got %d of %d arguments; usage: %s", len(args), n,
			strings.TrimSuffix(cmd.UseLine(), " [flags]"))
	}
}

// noArgs refuses arguments, which would otherwise be ignored: "wtc log prod" is
// not "wtc log --env prod".
func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return fmt.Errorf("%q takes no arguments, but got %q; see %s --help", cmd.CommandPath(), args[0], cmd.CommandPath())
}

// dimensions are the event fields to filter by. A noun is there for those whose
// known values the server lists.
var dimensions = map[string]struct {
	help, noun string
	known      func(*store.Facets) []string
}{
	"env":     {"environments", "environment", func(f *store.Facets) []string { return f.Envs }},
	"cluster": {"deploy clusters", "cluster", func(f *store.Facets) []string { return f.Clusters }},
	"service": {"services", "service", func(f *store.Facets) []string { return f.Services }},
	"repo":    {"source repos (owner/name)", "repo", func(f *store.Facets) []string { return f.Repos }},
	"owner":   {"owning teams", "team", func(f *store.Facets) []string { return f.Owners }},
	"actor":   {"people", "person", func(f *store.Facets) []string { return f.Actors }},
	"source":  {"sources, such as github or flux", "source", func(f *store.Facets) []string { return f.Sources }},
	"kind":    {help: "kinds: " + strings.Join(model.Kinds(), ", ") + " (default: all but reconcile, which changes nothing)"},
	"status":  {help: "statuses: " + strings.Join(model.Statuses(), ", ")},
}

// filters are the filter flags of one command, by dimension.
type filters map[string]*string

func addFilters(cmd *cobra.Command, names ...string) filters {
	f := filters{}
	for _, name := range names {
		f[name] = cmd.Flags().String(name, "", "only these "+dimensions[name].help+"; comma-separated")
	}
	return f
}

// apply adds the filters to the query. Kinds and statuses are a fixed set, so a
// wrong one is an error.
func (f filters) apply(params url.Values) error {
	for _, c := range []struct {
		name  string
		valid []string
	}{{"kind", model.Kinds()}, {"status", model.Statuses()}} {
		if f[c.name] == nil {
			continue
		}
		for _, v := range splitList(*f[c.name]) {
			if slices.Contains(c.valid, v) {
				continue
			}
			if near := nearest(v, c.valid); near != "" {
				return fmt.Errorf("--%s: %q is not a %s; did you mean %s?", c.name, v, c.name, near)
			}
			return fmt.Errorf("--%s: %q is not a %s; use one of %s", c.name, v, c.name, strings.Join(c.valid, ", "))
		}
	}
	for name, v := range f {
		if *v != "" {
			params.Set(name, *v)
		}
	}
	return nil
}

// explainNothing says on stderr why a query may have come back empty: a name the
// ledger has never seen, or nothing in the ledger at all. It reports whether it
// had anything to say. names maps dimensions to what was asked for.
func explainNothing(cmd *cobra.Command, flags *clientFlags, names ...map[string]string) bool {
	known, err := flags.resolve().Facets(cmd.Context())
	if err != nil {
		return false // the answer itself was fine
	}
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(cmd.ErrOrStderr(), format+"\n", args...) }
	if len(known.Sources) == 0 {
		say("Nothing has reached this server yet. wtc doctor shows its sources, and wtc demo adds sample data.")
		return true
	}
	said := false
	for _, asked := range names {
		for _, name := range slices.Sorted(maps.Keys(asked)) {
			d := dimensions[name]
			if d.known == nil {
				continue
			}
			values := d.known(&known)
			for _, v := range splitList(asked[name]) {
				if slices.Contains(values, v) || len(values) >= store.MaxFacetValues { // perhaps cut off
					continue
				}
				said = true
				hint := ""
				if near := nearest(v, values); near != "" {
					hint = "; did you mean " + near + "?"
				} else if len(values) > 0 && len(values) <= 10 {
					hint = "; known are " + strings.Join(values, ", ")
				}
				say("no %s is called %q%s", d.noun, v, hint)
			}
		}
	}
	return said
}

// values returns what was asked for, for explainNothing.
func (f filters) values() map[string]string {
	out := map[string]string{}
	for name, v := range f {
		out[name] = *v
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// nearest returns the candidate that s is probably a typo or a start of, or "".
func nearest(s string, candidates []string) string {
	s = strings.ToLower(s)
	best, bestDistance := "", min(3, len(s)/2+1) // a short name may differ in one letter
	for _, c := range candidates {
		lower := strings.ToLower(c)
		d := editDistance(s, lower)
		if len(s) >= 3 && strings.HasPrefix(lower, s) {
			d = min(d, 1)
		}
		if d < bestDistance {
			best, bestDistance = c, d
		}
	}
	return best
}

// editDistance counts the letters to add, drop or change to turn a into b.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			change := diagonal
			if a[i] != b[j] {
				change++
			}
			diagonal = row[j+1]
			row[j+1] = min(change, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

// shortList keeps a table narrow: the first few names and how many more.
func shortList(names []string) string {
	const most = 3
	if len(names) > most {
		return fmt.Sprintf("%s,+%d", strings.Join(names[:most-1], ","), len(names)-most+1)
	}
	return cmp.Or(strings.Join(names, ","), "-")
}
