package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestResolve(t *testing.T) {
	t.Setenv("WTC_ACTOR", "ana")
	run, st := cliWithStore(t)
	must := func(args string, want ...string) string {
		t.Helper()
		out, err := run(strings.Fields(args)...)
		if err != nil {
			t.Fatalf("wtc %s: %v\n%s", args, err, out)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("wtc %s: want %q in\n%s", args, w, out)
			}
		}
		return out
	}
	must("resolve", "No alert is firing.")
	fire := func(title string, ago time.Duration) string {
		t.Helper()
		e := &model.Event{
			ID: model.NewID(), TS: time.Now().Add(-ago), IngestedAt: time.Now(), Source: model.SourceAlertmanager, Kind: model.KindAlert,
			Status: model.StatusStarted, Env: "prod", Service: "db", Title: title, DedupKey: title,
		}
		if _, _, err := st.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	disk, queue, errors := fire("DiskFull: 91%", 72*time.Hour), fire("QueueBacklog", 5*time.Hour), fire("HighErrorRate", time.Hour)

	out := must("resolve", "ID", "ENV", "SERVICE", "SINCE", disk, queue, "DiskFull: 91%", "wtc resolve <id>")
	if strings.Contains(out, "newest 100") {
		t.Errorf("there are only three:\n%s", out)
	}
	if strings.Index(out, errors) > strings.Index(out, disk) {
		t.Errorf("the newest isn't first:\n%s", out)
	}
	must("resolve "+disk+" "+strings.ToLower(queue), "DiskFull: 91% is over, nobody knows since when\n", "QueueBacklog is over, nobody knows since when\n")
	must("resolve "+disk, "DiskFull: 91% was over already\n")
	must("resolve "+errors+" --at 20m", "HighErrorRate is over since ", "after 40 min")
	must("resolve", "No alert is firing.")
	must("show "+disk, "Marked as over by ana. Nobody knows when it ended.")
	if out := must("show "+errors, "Marked as over by ana."); strings.Contains(out, "Nobody knows") {
		t.Errorf("wtc show says\n%s", out)
	}
	must("resolve "+disk+" --json", `"resolved": false`)

	t.Setenv("WTC_ACTOR", "")
	for i := range 101 {
		disk = fire(fmt.Sprint("DiskFull on db-", i), time.Hour)
	}
	must("resolve", "These are the newest 100.")
	must("resolve " + disk)
	must("show "+disk, "Marked as over. Nobody knows when it ended.")

	for args, want := range map[string]string{
		"resolve --at 2h":                    "say which alert",
		"resolve " + disk + " --at soon":     "--at: \"soon\" is not a time",
		"resolve nonsense":                   "no event with id nonsense",
		"resolve 01KXGA0ZP6QQ9M129XYAR1KTSY": "no event with id",
	} {
		if out, err := run(strings.Fields(args)...); err == nil || !strings.Contains(out, want) {
			t.Errorf("wtc %s: %v, want %q in\n%s", args, err, want, out)
		}
	}
}
