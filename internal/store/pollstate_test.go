package store

import (
	"context"
	"testing"
	"time"
)

func TestPollWatermark(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// Unset → zero time, no error.
	got, err := s.PollWatermark(ctx, "org/app", "runs")
	if err != nil {
		t.Fatal(err)
	}
	if !got.IsZero() {
		t.Fatalf("unset watermark = %v, want zero", got)
	}

	t1 := time.Date(2026, 7, 13, 10, 0, 0, 0, time.UTC)
	if err := s.SetPollWatermark(ctx, "org/app", "runs", t1); err != nil {
		t.Fatal(err)
	}
	got, err = s.PollWatermark(ctx, "org/app", "runs")
	if err != nil || !got.Equal(t1) {
		t.Fatalf("watermark = %v err=%v, want %v", got, err, t1)
	}

	// Advance moves it forward.
	t2 := t1.Add(time.Hour)
	if err := s.SetPollWatermark(ctx, "org/app", "runs", t2); err != nil {
		t.Fatal(err)
	}
	// Regression attempt is ignored (monotonic).
	if err := s.SetPollWatermark(ctx, "org/app", "runs", t1); err != nil {
		t.Fatal(err)
	}
	got, _ = s.PollWatermark(ctx, "org/app", "runs")
	if !got.Equal(t2) {
		t.Fatalf("watermark = %v, want %v (must never move backward)", got, t2)
	}

	// Resources are independent.
	if err := s.SetPollWatermark(ctx, "org/app", "prs", t1); err != nil {
		t.Fatal(err)
	}
	got, _ = s.PollWatermark(ctx, "org/app", "prs")
	if !got.Equal(t1) {
		t.Fatalf("prs watermark = %v, want %v", got, t1)
	}
}

// Doctor tells when a poller last found something.
func TestPollWatermarkUpdated(t *testing.T) {
	s := openTestStore(t)
	updated := func(watermark time.Time) time.Time {
		t.Helper()
		time.Sleep(2 * time.Millisecond) // as precise as it is stored
		if err := s.SetPollWatermark(t.Context(), "org/app", "runs", watermark); err != nil {
			t.Fatal(err)
		}
		r, err := s.Doctor(t.Context(), time.Now())
		if err != nil || len(r.Poll) != 1 {
			t.Fatalf("poll state = %+v (%v)", r, err)
		}
		return r.Poll[0].UpdatedAt
	}
	at := time.Date(2026, 7, 13, 10, 0, 0, 0, time.UTC)
	first := updated(at)
	news := updated(at.Add(time.Hour))
	if !news.After(first) {
		t.Errorf("updated at %s, before that at %s", news, first)
	}
	if none := updated(at); !none.Equal(news) {
		t.Errorf("an older watermark counts as an update at %s", none)
	}
}

func TestConfigOverride(t *testing.T) {
	s := openTestStore(t)
	for _, value := range []string{`[{"match":{}}]`, `[]`} {
		if err := s.SetConfigOverride(t.Context(), "rules", value); err != nil {
			t.Fatal(err)
		}
		if got, ok, err := s.GetConfigOverride(t.Context(), "rules"); err != nil || !ok || got != value {
			t.Errorf("override = %q %v (%v), want %s", got, ok, err, value)
		}
	}
	if err := s.DeleteConfigOverride(t.Context(), "rules"); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.GetConfigOverride(t.Context(), "rules"); err != nil || ok {
		t.Errorf("deleted override = %q %v (%v)", got, ok, err)
	}
}

// Whatever a resource was last read for, doctor names it once.
func TestDoctorNamesEachResourceOnce(t *testing.T) {
	s := openTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	for resource, at := range map[string]time.Time{"runs": now, "deployments:0000000a": now.Add(-time.Hour), "deployments:0000000b": now.Add(-time.Minute)} {
		if err := s.SetPollWatermark(t.Context(), "acme/api", resource, at); err != nil {
			t.Fatal(err)
		}
	}
	r, err := s.Doctor(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Poll) != 2 || r.Poll[0].Resource != "deployments" || !r.Poll[0].Watermark.Equal(now.Add(-time.Minute)) || r.Poll[1].Resource != "runs" {
		t.Errorf("poll state: %+v", r.Poll)
	}
}
