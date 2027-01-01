package query

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/normalize"
	"github.com/migueljfsc/wtc/internal/store"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// BenchmarkWindowQueries runs the queries that read a whole window over 20k
// events carrying payloads of a realistic size.
func BenchmarkWindowQueries(b *testing.B) {
	st, err := store.Connect(testdb.New(b))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	start := time.Now().Add(-30 * 24 * time.Hour)
	body := `{"raw":"` + strings.Repeat("x", 4000) + `"}`
	envs := []string{"dev", "staging", "prod"}
	for i := range 20_000 {
		ev := &model.Event{
			ID: model.NewID(), TS: start.Add(time.Duration(i) * 2 * time.Minute), IngestedAt: time.Now(),
			Source: model.SourceFlux, Kind: model.KindDeploy, Status: model.StatusSucceeded,
			Env: envs[i%3], Service: fmt.Sprintf("svc-%d", i%20), Title: "deploy", DedupKey: fmt.Sprint(i),
			Artifact: fmt.Sprintf("ghcr.io/acme/app:sha-%07x", i/4), Payload: body, Facts: body,
		}
		if i%4 == 0 {
			ev.Kind, ev.Env, ev.Ref = model.KindBuild, "", fmt.Sprintf("%07x", i/4)
		}
		if i%8 >= 6 { // applied from a commit that a merge brought
			ev.Artifact, ev.Ref, ev.Repo = "", fmt.Sprintf("%07x%033d", i/8+0x800000, 0), "acme/"+ev.Service
			if i%8 == 6 {
				ev.Source, ev.Kind = model.SourceGitHub, model.KindMerge
				ev.Env, ev.Service = envs[(i+1)%3], fmt.Sprintf("svc-%d", (i+1)%20) // of the deploy that follows
				ev.Payload = fmt.Sprintf(`{"image_bumps":[{"file":"k.yaml","old":"sha-%07x","new":"sha-%07x"}],"raw":%q}`, i/4-1, i/4, body)
			}
		}
		if _, _, err := st.Ingest(ctx, ev); err != nil {
			b.Fatal(err)
		}
	}
	tags, err := normalize.NewTagResolver(nil)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	for name, run := range map[string]func() error{
		"needed": func() error {
			_, err := Needed(ctx, st, now.AddDate(0, 0, -15))
			return err
		},
		"log": func() error {
			events, _, err := st.ListEvents(ctx, store.Filter{Limit: 200})
			if err != nil {
				return err
			}
			return NameDeploys(ctx, st, tags, events)
		},
		"diff": func() error {
			_, err := Diff(ctx, st, tags, "staging", "prod", time.Time{}, store.AggScope{})
			return err
		},
		"matrix": func() error {
			_, err := VersionMatrix(ctx, st, tags, nil, time.Time{}, store.AggScope{}, model.Previews{"pr-*"})
			return err
		},
		"dora": func() error {
			_, err := DORA(ctx, st, tags, DORAInput{Since: start, Until: now})
			return err
		},
		"overdue": func() error {
			_, err := Overdue(ctx, st, tags, OverdueInput{Now: now})
			return err
		},
		"handoff": func() error {
			_, err := Handoff(ctx, st, tags, HandoffInput{Since: now.Add(-24 * time.Hour), Now: now})
			return err
		},
		"changesets": func() error {
			_, err := Changesets(ctx, st, tags, start, now, store.AggScope{}, model.DefaultPreviews)
			return err
		},
		"waiting": func() error {
			r, err := Changesets(ctx, st, tags, now.Add(-24*time.Hour), now, store.AggScope{}, model.DefaultPreviews)
			if err != nil {
				return err
			}
			return r.AddWaiting(ctx, st, tags, store.AggScope{}, model.DefaultPreviews, nil)
		},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := run(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
