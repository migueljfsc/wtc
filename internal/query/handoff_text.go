package query

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

// How many entries of a list go into a text, and how many changes of a service.
const (
	handoffMaxLines   = 50
	handoffMaxSlack   = 10
	handoffMaxChanges = 3
	handoffMaxReason  = 200
)

// Text renders the report for a terminal.
func (r *HandoffReport) Text() string { return r.write(Plain, handoffMaxLines, true, time.Local) }

// Markdown renders it for a document.
func (r *HandoffReport) Markdown() string {
	return r.write(Markdown, handoffMaxLines, true, time.Local)
}

// SlackText renders it for a channel, with or without why something failed.
func (r *HandoffReport) SlackText(reasons bool, zone *time.Location) string {
	return r.write(Slack, handoffMaxSlack, reasons, zone)
}

// handoffWriter puts a report into words.
type handoffWriter struct {
	strings.Builder
	m       Markup
	limit   int
	reasons bool
	zone    *time.Location
}

func (r *HandoffReport) write(m Markup, limit int, reasons bool, zone *time.Location) string {
	w := &handoffWriter{m: m, limit: limit, reasons: reasons, zone: zone}
	w.WriteString(m.title(fmt.Sprintf("Handoff: %s to %s", w.at(r.Since), w.at(r.Until))) + "\n")

	open, settled := r.entries(w)
	if len(open) == 0 {
		w.WriteString("\nNothing fires, is broken, rolled back or overdue.\n")
	}
	w.section("Needs a look", open)

	var passing []string
	for _, env := range r.Envs {
		if env.Changed == nil {
			passing = append(passing, fmt.Sprintf("%s %s", m.Escape(env.Env), env.brief()))
			continue
		}
		w.env(env)
	}
	if r.Previews.Total > 0 {
		passing = append(passing, "previews "+r.Previews.brief())
	}
	switch {
	case len(passing) > 0:
		fmt.Fprintf(&w.Builder, "\nAlso deployed: %s\n", strings.Join(passing, ", "))
	case len(r.Envs) == 0:
		w.WriteString("\nNothing was deployed.\n")
	}

	w.section("Resolved", settled)
	others := make([]string, len(r.Others), len(r.Others)+r.MoreOthers)
	for i, e := range r.Others {
		others[i] = w.other(e)
	}
	w.section("Other changes", others[:cap(others)])

	if len(r.NewServices) > 0 {
		fmt.Fprintf(&w.Builder, "\nFirst seen: %s\n", m.Escape(strings.Join(r.NewServices, ", ")))
	}
	switch r.Unmapped {
	case 0:
	case 1:
		w.WriteString("\n1 event has no environment, see wtc doctor\n")
	default:
		fmt.Fprintf(&w.Builder, "\n%d events have no environment, see wtc doctor\n", r.Unmapped)
	}
	return w.String()
}

// entries are the lines on what is still the case, and on what isn't any more.
func (r *HandoffReport) entries(w *handoffWriter) (open, settled []string) {
	add := func(still bool, line string) {
		if still {
			open = append(open, line)
		} else {
			settled = append(settled, line)
		}
	}
	for _, a := range r.Alerts {
		add(a.Firing, w.alert(a, r.Until))
	}
	for _, f := range r.Failures {
		add(f.Fixed == nil, w.failure(f))
	}
	for _, d := range r.Rollbacks {
		add(d.Until == nil, w.detour(d))
	}
	for _, d := range r.Hotfixes {
		line := w.detour(d)
		switch {
		case d.Until != nil:
		case d.Stopped != nil:
			line += "\n  " + w.m.Escape(fmt.Sprintf("By hand, and Flux may be suspended there: %s, %s", d.Stopped.What, d.Stopped.Detail))
		default:
			line += "\n  By hand: Flux puts its own version back unless git has this one"
		}
		add(d.Until == nil, line)
	}
	for _, i := range r.Overdue {
		add(true, w.overdue(i))
	}
	return open, settled
}

func (w *handoffWriter) at(t time.Time) string { return t.In(w.zone).Format("Jan 2 15:04") }

// section writes a list. An entry can have more lines, which are indented already.
func (w *handoffWriter) section(name string, entries []string) {
	if len(entries) == 0 {
		return
	}
	fmt.Fprintf(&w.Builder, "\n%s\n", w.m.section(name))
	w.list(entries)
}

func (w *handoffWriter) list(entries []string) {
	for _, e := range entries[:min(len(entries), w.limit)] {
		w.WriteString(w.m.bullet + e + "\n")
	}
	if more := len(entries) - w.limit; more > 0 {
		fmt.Fprintf(&w.Builder, "%sand %d more\n", w.m.bullet, more)
	}
}

func (w *handoffWriter) where(e model.Event) string {
	return w.m.Escape("[" + cmp.Or(model.Names(e.Envs()), "unmapped") + "]")
}

func (w *handoffWriter) alert(a HandoffAlert, now time.Time) string {
	lasted := model.Span(time.Duration(a.LastedMS) * time.Millisecond)
	began := a.Event.Began()
	var state string
	switch {
	case a.Firing:
		state = w.m.bold("firing for " + model.Span(now.Sub(began)))
		if a.Times > 1 {
			state += fmt.Sprintf(", %d times by now", a.Times)
		}
	case a.Unsure && a.LastedMS == 0:
		state = fmt.Sprintf("began %s, nobody knows when it ended", w.at(began))
	case a.Times > 1:
		if a.Unsure {
			lasted += " or more"
		}
		state = fmt.Sprintf("%d times, %s in all, last at %s", a.Times, lasted, w.at(began))
	default:
		state = fmt.Sprintf("lasted %s, %s", lasted, w.at(began))
	}
	line := fmt.Sprintf("%s %s, %s", w.where(a.Event), w.m.Headline(a.Event, 0), state)
	switch c := a.Cause; {
	case c == nil:
	case c.Event != nil:
		line += "\n  Likely cause: " + w.m.CauseLine(a.Event, c)
	case a.Firing:
		line += "\n  " + w.m.Escape(c.NoneFor(a.Event))
	}
	return line
}

func (w *handoffWriter) failure(f HandoffFailure) string {
	f.Event.Title = f.Event.TitleOnce()
	line := fmt.Sprintf("%s %s %s ", w.where(f.Event), w.m.Subject(f.Event), w.m.bold(string(f.Event.Status)))
	if f.Times > 1 {
		line += fmt.Sprintf("%d times since %s, last at %s", f.Times, w.at(f.Since), w.at(f.Last))
	} else {
		line += w.at(f.Since)
	}
	switch {
	case f.RolledBack != nil:
		line += ", rolled back" + w.version(" to %s", f.RolledBack) + " " + w.at(f.RolledBack.TS)
	case f.Fixed == nil:
	case f.Fixed.Kind == model.KindRemoval:
		line += ", removed " + w.at(f.Fixed.TS)
	default:
		line += "," + w.version(" %s", f.Fixed) + " works since " + w.at(f.Fixed.TS)
	}
	line += ": " + w.m.Headline(f.Event, 0)
	if reason := w.m.Reason(f.Reason, handoffMaxReason); f.Fixed == nil && reason != "" && w.reasons {
		line += "\n  Why: " + reason
	}
	return line
}

// version puts the version of a deploy into words, or nothing if it isn't known.
func (w *handoffWriter) version(words string, e *model.Event) string {
	if e.Deployed == nil {
		return ""
	}
	return fmt.Sprintf(words, w.m.Escape(e.Deployed.Version))
}

func (w *handoffWriter) detour(d HandoffDetour) string {
	line := fmt.Sprintf("%s %s", w.where(d.Event), w.m.Subject(d.Event))
	if d.From != "" && (d.Event.Deployed == nil || d.From != d.Event.Deployed.Version) {
		line += ", from " + w.m.Escape(d.From)
	}
	line += ", " + w.at(d.Event.TS)
	switch u := d.Until; {
	case u == nil:
	case u.Kind == model.KindRemoval:
		line += ", removed " + w.at(u.TS)
	default:
		line += ", replaced" + w.version(" by %s", u) + " " + w.at(u.TS)
	}
	return line
}

func (w *handoffWriter) overdue(i OverdueItem) string {
	line := w.m.Overdue(i) + ", " + w.m.Escape(i.Detail)
	if i.Env != "" {
		line = w.m.Escape("["+i.Env+"]") + " " + line
	}
	if i.Note != "" {
		line += "\n  " + w.m.Escape(strings.ToUpper(i.Note[:1])+i.Note[1:])
	}
	if reason := w.m.Reason(i.Reason, handoffMaxReason); reason != "" && w.reasons {
		line += "\n  Why: " + reason
	}
	return line
}

func (w *handoffWriter) other(e model.Event) string {
	line := w.where(e) + " " + w.m.Headline(e, 0)
	if e.Actor != "" && e.Actor != string(e.Source) {
		line += " (" + w.m.Escape(e.Actor) + ")"
	}
	line += ", "
	if e.Status != model.StatusSucceeded {
		line += string(e.Status) + " "
	}
	return line + w.at(e.TS)
}

// brief counts deploys, as in "12 (1 failed)".
func (s EnvStats) brief() string {
	if s.Failed > 0 {
		return fmt.Sprintf("%d (%d failed)", s.Total, s.Failed)
	}
	return fmt.Sprint(s.Total)
}

func (w *handoffWriter) env(env HandoffEnv) {
	head := count(env.Total, "deploy")
	if env.Failed > 0 {
		head += fmt.Sprintf(", %d failed", env.Failed)
	}
	if env.Rollbacks > 0 {
		head += ", " + count(env.Rollbacks, "rollback")
	}
	fmt.Fprintf(&w.Builder, "\n%s\n", w.m.section(w.m.Escape(cmp.Or(env.Env, "(unmapped)"))+": "+head))
	if len(env.Changed) == 0 {
		w.WriteString("The same versions run as before.\n")
	}
	lines := make([]string, len(env.Changed))
	for i, s := range env.Changed {
		lines[i] = w.step(s)
	}
	w.list(lines)
	if len(env.SameVersion) == 0 {
		return
	}
	lines = make([]string, len(env.SameVersion))
	for i, c := range env.SameVersion {
		lines[i] = w.m.bold(w.m.Escape(strings.Join(c.Services, ", "))) + ": " + w.m.Headline(c.Deploy, 0)
	}
	w.WriteString("\nWithout a new version:\n")
	w.list(lines)
}

// step says which version a service got, and what is new in it.
func (w *handoffWriter) step(s HandoffService) string {
	line := w.m.bold(w.m.Escape(s.Service)) + " "
	if s.Current == "" {
		line += w.m.Escape(s.Next) + ", no version known before"
	} else {
		line += w.m.Escape(s.Current) + " → " + w.m.Escape(s.Next)
	}
	var changes []string
	for _, c := range s.Changes[:min(len(s.Changes), handoffMaxChanges)] {
		changes = append(changes, w.change(c, s.Service))
	}
	if more := s.Total - len(changes); more > 0 {
		changes = append(changes, fmt.Sprintf("%d more", more))
	}
	if s.Back {
		line += ", an older version"
		if len(changes) > 0 {
			line += ", without"
		}
	}
	switch {
	case len(changes) > 0 && !s.Complete:
		changes = append(changes, "maybe more")
	case len(changes) == 0 && s.Deploy.Deployed != nil && s.Deploy.Deployed.Title != "":
		changes = append(changes, w.m.Headline(s.Deploy, 0))
	}
	if len(changes) == 0 {
		return line
	}
	return line + ": " + strings.Join(changes, ", ")
}

func (w *handoffWriter) change(c PendingChange, service string) string {
	about := c.Number
	if c.Actor != "" {
		about += " by " + c.Actor
	}
	if aside := c.Aside(service); aside != "" {
		about += ", " + aside
	}
	text := w.m.Escape(fmt.Sprintf("%s (%s)", c.Title, about))
	if c.URL != "" {
		text = w.m.link(c.URL, text)
	}
	return text
}
