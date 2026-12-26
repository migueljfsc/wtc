package argocd

import (
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestGoldenAppDeleted(t *testing.T) {
	ev, facts, suppress := Normalize(loadNotification(t, "app_deleted.json"), testNow)
	if err := ev.Validate(); err != nil {
		t.Fatalf("invalid: %v", err)
	}
	if ev.Kind != model.KindRemoval || ev.Status != model.StatusSucceeded || ev.Title != "Application cascade: deleted" {
		t.Errorf("%s %s %q", ev.Kind, ev.Status, ev.Title)
	}
	if want := time.Date(2026, 12, 26, 15, 5, 58, 0, time.UTC); !ev.TS.Equal(want) {
		t.Errorf("ts %v, want when it was deleted, %v", ev.TS, want)
	}
	if ev.DedupKey != "argocd:cascade:deleted:2026-12-26T15:05:58Z" || suppress != ev.DedupKey {
		t.Errorf("key %q, suppression %q", ev.DedupKey, suppress)
	}
	if ev.Ref != fixtureSha || ev.DurationMS != nil {
		t.Errorf("ref %q, duration %v; want what ran until then, and not how long its sync took", ev.Ref, ev.DurationMS)
	}
	if facts.ObjectKind != "Application" || facts.ObjectName != "cascade" || facts.Reason != "Deleted" {
		t.Errorf("facts %+v", facts)
	}
}

func TestAppDeleted(t *testing.T) {
	deleted := func(change func(*Notification)) *model.Event {
		t.Helper()
		n := loadNotification(t, "app_deleted.json")
		change(n)
		ev, _, _ := Normalize(n, testNow)
		return ev
	}
	// The one who synced it isn't the one who deleted it.
	if ev := deleted(func(n *Notification) { n.TriggeredBy = "alice" }); ev.Actor != "argocd" {
		t.Errorf("actor %q", ev.Actor)
	}
	// Its health while its resources disappear is not an incident.
	if ev := deleted(func(n *Notification) { n.HealthStatus = "Degraded" }); ev.Kind != model.KindRemoval || ev.Status != model.StatusSucceeded {
		t.Errorf("degraded: %s %s", ev.Kind, ev.Status)
	}
	// The commit of a sync that failed isn't what ran.
	if ev := deleted(func(n *Notification) { n.OperationPhase = "Failed" }); ev.Kind != model.KindRemoval || ev.Ref != "" {
		t.Errorf("after a failed sync: %s, ref %q", ev.Kind, ev.Ref)
	}
	if ev := deleted(func(n *Notification) { n.Cluster = "argo-dev" }); !strings.HasPrefix(ev.DedupKey, "argocd:argo-dev/cascade:deleted:") {
		t.Errorf("key %q", ev.DedupKey)
	}
	for _, finalizers := range [][]string{
		{"resources-finalizer.argocd.argoproj.io/background"},
		{"example.com/hold", "resources-finalizer.argocd.argoproj.io/foreground"},
	} {
		if ev := deleted(func(n *Notification) { n.Finalizers = finalizers }); ev.Kind != model.KindRemoval {
			t.Errorf("%v: %s", finalizers, ev.Kind)
		}
	}
}

// Its sync went on for a while and then succeeded. That's no new deploy.
func TestAppDeletedMidSync(t *testing.T) {
	first, _, _ := Normalize(loadNotification(t, "app_deleted_mid_sync.json"), testNow)
	last, _, _ := Normalize(loadNotification(t, "app_deleted_mid_sync_done.json"), testNow)
	if first.Kind != model.KindRemoval || last.Kind != model.KindRemoval || first.DedupKey != last.DedupKey || !first.TS.Equal(last.TS) {
		t.Errorf("%s %s at %v, then %s %s at %v", first.Kind, first.DedupKey, first.TS, last.Kind, last.DedupKey, last.TS)
	}
}

// Without Argo CD's own finalizer, what it deployed keeps running.
func TestAppDeletedResourcesKept(t *testing.T) {
	ev, _, _ := Normalize(loadNotification(t, "app_deleted_kept.json"), testNow)
	if ev.Kind != model.KindDeploy || !strings.Contains(ev.DedupKey, "argocd:foreign:2026-12-26T") {
		t.Errorf("%s %s, want the row of its last sync", ev.Kind, ev.DedupKey)
	}
}

func TestAppDeletedNeverSynced(t *testing.T) {
	if ev, _, _ := Normalize(loadNotification(t, "app_deleted_never_synced.json"), testNow); ev != nil {
		t.Errorf("nothing ever ran, got %+v", ev)
	}
	// Deleted before Argo CD had looked at it.
	n, err := Parse([]byte(`{"app":"web","syncedRevision":"","operationPhase":null,"healthStatus":null,"deletedAt":"2026-12-26T15:05:58Z","finalizers":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if ev, _, _ := Normalize(n, testNow); ev != nil {
		t.Errorf("%+v", ev)
	}
}

// Its resources were there before the app, so Argo CD never had to sync it.
func TestAppDeletedAdopted(t *testing.T) {
	n := loadNotification(t, "app_deleted_adopted.json")
	if ev, _, _ := Normalize(n, testNow); ev == nil || ev.Kind != model.KindRemoval {
		t.Errorf("%+v, want a removal", ev)
	}
	n.SyncStatus = "Unknown" // it couldn't even be compared
	if ev, _, _ := Normalize(n, testNow); ev != nil {
		t.Errorf("%+v", ev)
	}
}

func TestTemplateWithout(t *testing.T) {
	for file, want := range map[string]string{
		"sync_succeeded.json":    "which commit was synced",
		"unsynced_revision.json": "whether an app was deleted",
		"app_deleted.json":       "",
	} {
		if got := loadNotification(t, file).Missing(); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
	if _, err := Parse([]byte(`{"app":"web","operationPhase":"Succeeded","deletedAt":"yesterday"}`)); err == nil {
		t.Error("a deletion time that can't be read went through")
	}
}
