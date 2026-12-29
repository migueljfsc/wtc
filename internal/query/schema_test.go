package query

import (
	"testing"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
)

func TestSchemaChange(t *testing.T) {
	migration := change{name: "goose up: 0042_add_orders.sql", ago: 5 * time.Minute, kind: model.KindSchemaChange, status: model.StatusSucceeded, env: "prod", svc: "api"}
	infra := change{name: "terraform apply", ago: 5 * time.Minute, kind: model.KindInfraChange, status: model.StatusSucceeded, env: "prod", svc: "api"}
	st, alert := ledger(t, migration, infra)
	cause, err := AlertCause(t.Context(), st, defaultTags(t), alert)
	if err != nil {
		t.Fatal(err)
	}
	if cause == nil || cause.Event == nil || cause.Event.Title != migration.name {
		t.Errorf("cause = %+v, want the migration", cause)
	}
}
