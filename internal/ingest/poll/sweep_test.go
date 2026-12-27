package poll

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// sweeper polls /<repo> of a server that answers as reply says.
type sweeper struct {
	*Poller
	t     *testing.T
	api   *API
	repos []string
	at    time.Time
	asked []string
	reply func(w http.ResponseWriter, repo string)
}

func newSweeper(t *testing.T, repos ...string) *sweeper {
	s := &sweeper{t: t, repos: repos, at: time.Date(2026, 7, 20, 12, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		repo := strings.TrimPrefix(r.URL.Path, "/")
		s.asked = append(s.asked, repo)
		w.Header().Set("Date", s.at.Add(-5*time.Minute).Format(http.TimeFormat)) // its clock is another one
		if s.reply != nil {
			s.reply(w, repo)
		}
	}))
	t.Cleanup(srv.Close)
	s.api = NewAPI("github", srv.URL, nil)
	s.Poller = &Poller{Source: "github", Interval: time.Minute, Status: NewStatus(), Log: slog.New(slog.DiscardHandler), now: func() time.Time { return s.at }}
	return s
}

// sweep goes on by d first, and returns the repos that were asked about.
func (s *sweeper) sweep(d time.Duration) []string {
	s.at, s.asked = s.at.Add(d), nil
	s.Sweep(s.t.Context(), func(context.Context) ([]string, []Failure) { return s.repos, nil }, Step{"runs", func(ctx context.Context, repo string) error {
		_, err := s.api.Get(ctx, "/"+repo, nil, nil)
		return err
	}})
	return s.asked
}

func (s *sweeper) expect(what string, got []string, want ...string) {
	s.t.Helper()
	if !slices.Equal(got, want) {
		s.t.Errorf("%s: asked about %q, want %q", what, got, want)
	}
}

func (s *sweeper) failing(what string, want ...string) string {
	s.t.Helper()
	h := s.Status.Health()[0]
	if !slices.Equal(h.Repos, want) {
		s.t.Errorf("%s: failing %q, want %q", what, h.Repos, want)
	}
	return h.Error
}

func TestSweepWaitsAtTheLimit(t *testing.T) {
	later := func(d time.Duration) string { // by the server's clock
		return strconv.FormatInt(time.Date(2026, 7, 20, 11, 55, 0, 0, time.UTC).Add(d).Unix(), 10)
	}
	for name, tt := range map[string]struct {
		code   int
		header map[string]string
		body   string
		wait   time.Duration
	}{
		"GitHub's hour is used up": {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": later(30 * time.Minute)}, `{"message":"API rate limit exceeded"}`, 30 * time.Minute},
		"GitLab's minute":          {429, map[string]string{"RateLimit-Remaining": "0", "RateLimit-Reset": later(40 * time.Second)}, "Retry later", 40 * time.Second},
		"it says how long":         {429, map[string]string{"Retry-After": "120", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": later(time.Minute)}, "", 2 * time.Minute},
		"it doesn't":               {403, nil, `{"message":"You have exceeded a secondary rate limit."}`, time.Minute},
		"too long to believe":      {429, map[string]string{"Retry-After": "864000"}, "", time.Hour},
		"the token is wrong":       {401, nil, `{"message":"Bad credentials"}`, 10 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSweeper(t, "a", "b", "c")
			s.reply = func(w http.ResponseWriter, repo string) {
				if repo == "b" {
					for k, v := range tt.header {
						w.Header().Set(k, v)
					}
					w.WriteHeader(tt.code)
					_, _ = w.Write([]byte(tt.body))
				}
			}
			s.expect("the first sweep", s.sweep(0), "a", "b")
			if e := s.failing("not read", "b", "c"); !strings.Contains(e, "asks again at "+s.at.Add(tt.wait).Format("15:04")+" UTC") {
				t.Errorf("error %q", e)
			}
			s.expect("too early", s.sweep(tt.wait-time.Second))
			s.failing("meanwhile", "b", "c")

			s.reply = nil
			s.expect("then it goes on where it was", s.sweep(2*time.Second), "b", "c", "a")
			s.failing("all well")
			s.expect("and as usual", s.sweep(time.Minute), "a", "b", "c")
		})
	}
}

// Without a word on how long, it waits twice as long each time.
func TestSweepWaitsLongerEachTime(t *testing.T) {
	s := newSweeper(t, "a")
	s.reply = func(w http.ResponseWriter, _ string) { w.WriteHeader(http.StatusTooManyRequests) }
	s.expect("first", s.sweep(0), "a")
	for _, wait := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		s.expect("early", s.sweep(wait*time.Minute-time.Second))
		s.expect("on time", s.sweep(time.Second), "a")
	}
	s.reply = nil
	s.sweep(time.Hour)
	s.reply = func(w http.ResponseWriter, _ string) { w.WriteHeader(http.StatusTooManyRequests) }
	s.expect("again", s.sweep(time.Minute), "a")
	s.expect("which is a new start", s.sweep(time.Minute), "a")
}

// GitHub counts what it refuses, and asks clients not to repeat it.
func TestSweepLeavesOutWhatIsRefused(t *testing.T) {
	s := newSweeper(t, "a", "b", "c")
	s.reply = func(w http.ResponseWriter, repo string) {
		switch repo {
		case "a":
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case "b":
			http.Error(w, `{"message":"Resource not accessible by personal access token"}`, http.StatusForbidden)
		case "c":
			http.Error(w, "", http.StatusBadGateway)
		}
	}
	s.expect("first", s.sweep(0), "a", "b", "c")
	s.expect("next", s.sweep(time.Minute), "c")
	if e := s.failing("still", "a", "b", "c"); !strings.Contains(e, "Not Found") {
		t.Errorf("error %q", e)
	}
	s.expect("later", s.sweep(10*time.Minute), "a", "b", "c")
}

// The reason that concerns everything goes before that of a repo which failed earlier.
func TestSweepSaysWhyItStopped(t *testing.T) {
	s := newSweeper(t, "a", "b")
	s.reply = func(w http.ResponseWriter, repo string) {
		if repo == "a" {
			w.WriteHeader(http.StatusNotFound)
		} else if s.at.Minute() > 0 {
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}
	s.sweep(0)
	s.sweep(time.Minute)
	if e := s.failing("both", "a", "b"); !strings.Contains(e, "HTTP 429") {
		t.Errorf("error %q", e)
	}
	s.reply = nil
	s.sweep(time.Minute)
	if e := s.failing("only one", "a"); !strings.Contains(e, "HTTP 404") {
		t.Errorf("error %q", e)
	}
}

func TestSweepStopsWhenFindingReposHitsTheLimit(t *testing.T) {
	s := newSweeper(t)
	limited := &StatusError{Code: 403, Limited: true, Wait: time.Hour, text: "HTTP 403: slow down"}
	s.Sweep(t.Context(), func(context.Context) ([]string, []Failure) {
		return []string{"a"}, []Failure{{"finding the repos", limited}}
	}, Step{"runs", func(context.Context, string) error { return errors.New("asked anyway") }})
	if e := s.failing("only that", "finding the repos"); !strings.Contains(e, "slow down; asks again at 13:00 UTC") {
		t.Errorf("error %q", e)
	}
	s.expect("too early", s.sweep(time.Minute))
}

func TestAPIKnowsWhatIsUnchanged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `W/"1"`)
		if r.Header.Get("If-None-Match") == `W/"1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(r.Header.Get("Authorization") + r.Header.Get("Accept") + r.URL.RawQuery))
	}))
	t.Cleanup(srv.Close)
	api := NewAPI("github", srv.URL, http.Header{"Authorization": {"Bearer t"}, "Accept": {"json"}})
	first, err := api.Get(t.Context(), "/x", map[string][]string{"page": {"1"}}, http.Header{"Accept": {"raw"}})
	if err != nil || string(first.Body) != "Bearer trawpage=1" || first.ETag != `W/"1"` || first.Unchanged {
		t.Fatalf("%+v, %v", first, err)
	}
	if next, err := api.Get(t.Context(), "/x", nil, IfChanged(first.ETag)); err != nil || !next.Unchanged || next.ETag != first.ETag {
		t.Errorf("%+v, %v", next, err)
	}
	if again, err := api.Get(t.Context(), "/x", nil, IfChanged("")); err != nil || string(again.Body) != "Bearer tjson" {
		t.Errorf("%+v, %v", again, err)
	}
}

// The ETag of the last page says nothing about the ones before it.
func TestResourceReadsLongListingsAgain(t *testing.T) {
	st, err := store.Connect(testdb.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	engine, err := normalize.NewEngine(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &Poller{Source: "github", Store: st, Engine: normalize.NewEngineHolder(engine), Log: slog.New(slog.DiscardHandler)}
	for pages, want := range map[int][]string{1: {"", "etag 1"}, 2: {"", "", "", ""}} {
		var known []string
		for range 2 {
			if err := p.Resource(t.Context(), "acme/api", strconv.Itoa(pages), "runs", func(_ context.Context, q Query) (Page, error) {
				known = append(known, q.ETag)
				return Page{Answer: Answer{ETag: "etag " + strconv.Itoa(q.Page), Unchanged: q.ETag != ""}, More: q.Page < pages}, nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if !slices.Equal(known, want) {
			t.Errorf("%d pages: asked with %q, want %q", pages, known, want)
		}
	}
}
