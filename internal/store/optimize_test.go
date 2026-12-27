package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/store/testdb"
)

// Without statistics SQLite reads every deploy to find those of one service.
func TestServiceQueriesUseTheServiceIndex(t *testing.T) {
	testdb.NeedsSQLite(t)
	s := openTestStore(t)
	at := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	for i := range optimizeEvery {
		e := testEvent(fmt.Sprintf("d:%d", i), at.Add(time.Duration(i)*time.Minute), func(e *model.Event) {
			e.Kind, e.Service, e.Env = model.KindDeploy, fmt.Sprintf("svc-%d", i%100), "prod"
		})
		if _, _, err := s.Ingest(t.Context(), e); err != nil {
			t.Fatal(err)
		}
	}
	var id, parent, unused int
	var plan string
	err := s.readDB.QueryRowContext(t.Context(), `EXPLAIN QUERY PLAN SELECT * FROM events
		WHERE env IN ('prod') AND service IN ('svc-7') AND kind IN ('deploy') ORDER BY ts DESC, id DESC LIMIT 50`,
	).Scan(&id, &parent, &unused, &plan)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "idx_events_service_ts") {
		t.Errorf("plan is %q", plan)
	}
}
