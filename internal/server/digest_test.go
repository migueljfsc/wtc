package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

func daily(t *testing.T, at ...string) (out []time.Time) {
	t.Helper()
	for _, s := range at {
		parsed, err := time.Parse("15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, parsed)
	}
	return out
}

func TestWhenADigestIsDue(t *testing.T) {
	lisbon, err := time.LoadLocation("Europe/Lisbon")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		at              []string
		zone            *time.Location
		now, due, until string
	}{
		"in the morning":      {[]string{"09:00"}, time.UTC, "2026-07-01T08:59:59Z", "2026-06-30T09:00:00Z", "2026-07-01T09:00:00Z"},
		"at the very moment":  {[]string{"09:00"}, time.UTC, "2026-07-01T09:00:00Z", "2026-07-01T09:00:00Z", "2026-07-02T09:00:00Z"},
		"shifts, in no order": {[]string{"21:00", "09:00"}, time.UTC, "2026-07-01T12:00:00Z", "2026-07-01T09:00:00Z", "2026-07-01T21:00:00Z"},
		"after the last one":  {[]string{"09:00", "21:00"}, time.UTC, "2026-12-31T22:00:00Z", "2026-12-31T21:00:00Z", "2027-01-01T09:00:00Z"},
		"summer time":         {[]string{"09:00"}, lisbon, "2026-07-01T08:30:00Z", "2026-07-01T08:00:00Z", "2026-07-02T08:00:00Z"},
		"the night it ends":   {[]string{"09:00"}, lisbon, "2026-10-24T20:00:00Z", "2026-10-24T08:00:00Z", "2026-10-25T09:00:00Z"},
		"another day there":   {[]string{"00:30"}, lisbon, "2026-07-01T23:45:00Z", "2026-07-01T23:30:00Z", "2026-07-02T23:30:00Z"},
	} {
		now, err := time.Parse(time.RFC3339, c.now)
		if err != nil {
			t.Fatal(err)
		}
		d := DigestScheduler{Digest: Digest{At: daily(t, c.at...), Zone: c.zone}}
		due, next := d.around(now)
		if got := due.UTC().Format(time.RFC3339); got != c.due {
			t.Errorf("%s: due at %s", name, got)
		}
		if got := next.UTC().Format(time.RFC3339); got != c.until {
			t.Errorf("%s: next at %s", name, got)
		}
	}
}

// A restart neither moves a digest nor loses one.
func TestDigestsAfterRestarts(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	down, posts := false, 0
	said := ""
	slack := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		said = string(body)
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		posts++
	}))
	t.Cleanup(slack.Close)
	var since time.Time
	at := func(day int, clock string) time.Time {
		c := daily(t, clock)[0]
		return time.Date(2026, 7, day, c.Hour(), c.Minute(), 0, 0, time.UTC)
	}
	for _, step := range []struct {
		what  string
		now   time.Time
		since time.Time // zero if none is posted
		down  bool
	}{
		{"the first start", at(1, "15:00"), time.Time{}, false},
		{"again", at(1, "16:00"), time.Time{}, false},
		{"the next morning", at(2, "09:00"), at(1, "15:00"), false},
		{"restarted", at(2, "09:01"), time.Time{}, false},
		{"Slack is down", at(3, "09:00"), time.Time{}, true},
		{"it is back", at(3, "09:05"), at(2, "09:00"), false},
		{"wtc was down in the morning", at(4, "11:00"), at(3, "09:05"), false},
		{"months later", at(90, "10:00"), at(83, "10:00"), false},
	} {
		down, since = step.down, time.Time{}
		before := posts
		// Each time another process, which knows only what the ledger says.
		d := NewDigestScheduler(st, func(_ context.Context, from time.Time, _ store.AggScope) (*query.HandoffReport, error) {
			since = from
			return &query.HandoffReport{Since: from, Until: step.now}, nil
		}, Digest{Webhook: slack.URL, At: daily(t, "09:00"), Zone: time.FixedZone("here", 0)}, slog.New(slog.DiscardHandler))
		if err := d.post(t.Context(), step.now); (err != nil) != step.down {
			t.Errorf("%s: %v", step.what, err)
		}
		if posted := posts > before; posted != !step.since.IsZero() || posted && !since.Equal(step.since) {
			t.Errorf("%s: posted %v, since %v", step.what, posted, since)
		}
	}
	if !strings.Contains(said, "Sep 21 10:00 to Sep 28 10:00") {
		t.Errorf("in the digest's own time zone: %s", said)
	}
	broken := NewDigestScheduler(st, func(context.Context, time.Time, store.AggScope) (*query.HandoffReport, error) {
		return nil, errors.New("database is gone")
	}, Digest{Webhook: slack.URL, At: daily(t, "09:00"), Zone: time.UTC}, slog.New(slog.DiscardHandler))
	if err := broken.post(t.Context(), at(91, "10:00")); err == nil {
		t.Error("a report that fails is no digest")
	}
}
