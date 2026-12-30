package query

import (
	"cmp"
	"fmt"
	"html"
	"slices"
	"strings"

	"github.com/migueljfsc/wtc/internal/model"
)

// Markup is how a medium writes text.
type Markup struct {
	Escape  func(string) string
	link    func(url, text string) string // both are escaped
	bold    func(string) string
	title   func(string) string
	section func(string) string
	bullet  string
}

func asIs(s string) string { return s }

func around(mark string) func(string) string {
	return func(s string) string { return mark + s + mark }
}

// The media that wtc writes for.
var (
	Plain = Markup{
		Escape: asIs, link: func(_, text string) string { return text }, bold: asIs,
		title: asIs, section: asIs, bullet: "- ",
	}
	HTML  = Markup{Escape: html.EscapeString, link: Plain.link}
	Slack = Markup{
		// The three characters that mean something in its mrkdwn.
		Escape: strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace,
		link:   func(url, text string) string { return fmt.Sprintf("<%s|%s>", url, text) },
		bold:   around("*"), title: around("*"), section: around("*"), bullet: "• ",
	}
	Markdown = Markup{
		Escape: markdownText.Replace,
		link:   func(url, text string) string { return fmt.Sprintf("[%s](%s)", text, url) },
		bold:   around("**"),
		title:  func(s string) string { return "# " + s }, section: func(s string) string { return "## " + s + "\n" }, bullet: "- ",
	}
)

// Subject is what happened to what: "deploy api 103-d129238 by dave".
func (m Markup) Subject(ev model.Event) string {
	words := []string{string(ev.Kind), cmp.Or(model.Names(ev.Services()), ev.Repo)}
	if ev.Deployed != nil {
		words = append(words, ev.Deployed.Version)
	}
	if ev.Actor != "" && ev.Actor != string(ev.Source) {
		words = append(words, "by "+ev.Actor)
	}
	return m.Escape(strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == "" }), " "))
}

// Headline names what a deploy brought, which can be several changes, or else is the title.
func (m Markup) Headline(ev model.Event, brought int) string {
	text := m.Escape(ev.Headline())
	if url := ev.Link(); url != "" {
		text = m.link(url, text)
	}
	if ev.Deployed != nil && ev.Deployed.Title != "" && brought > 1 {
		text += fmt.Sprintf(" and %d more", brought-1)
	}
	return text
}

// CauseLine says in one line what probably set an alert off.
func (m Markup) CauseLine(alert model.Event, c *Cause) string {
	e := c.Event
	what := m.Headline(*e, c.Brought)
	if e.Deployed != nil {
		what = m.Subject(*e) + ", " + what
	} else if e.Actor != "" {
		what += " by " + m.Escape(e.Actor)
	}
	when := model.Span(alert.Began().Sub(e.TS)) + " before"
	if e.Status.Broken() {
		when = string(e.Status) + " " + when
	}
	var why []string
	if slices.Contains(e.Envs(), alert.Env) {
		why = append(why, "same environment")
	}
	if slices.Contains(e.Services(), alert.Service) {
		why = append(why, "same service")
	}
	return fmt.Sprintf("%s, %s · %s", what, when, strings.Join(why, ", "))
}

// Overdue says what should have happened by now.
func (m Markup) Overdue(i OverdueItem) string {
	what := m.Escape(i.What)
	if i.URL != "" {
		what = m.link(i.URL, what)
	}
	return fmt.Sprintf("%s %s, %s", m.bold(OverdueTitle(i.Check)+":"), m.Escape(i.Subject), what)
}

// Reason is why something failed, on one line of at most limit characters.
func (m Markup) Reason(reason string, limit int) string {
	line := []rune(strings.Join(strings.Fields(reason), " "))
	if len(line) > limit {
		return m.Escape(string(line[:limit-1]) + "…")
	}
	return m.Escape(string(line))
}
