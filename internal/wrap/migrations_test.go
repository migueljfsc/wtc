package wrap

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/migueljfsc/wtc/internal/model"
	"github.com/migueljfsc/wtc/internal/query"
	"github.com/migueljfsc/wtc/internal/store"
)

func TestWhichMigration(t *testing.T) {
	for command, title := range map[string]string{
		"flyway -url=jdbc:postgresql://db/shop -user=app -password=x migrate": "flyway migrate",
		"docker run --rm flyway/flyway:11-alpine -configFiles=f.toml migrate": "flyway migrate",
		"mvn -B flyway:migrate":                                  "flyway:migrate",
		"./gradlew :db:flywayMigrate":                            "flywayMigrate",
		"mvn liquibase:update":                                   "liquibase:update",
		"liquibase --url=jdbc:x --changelog-file=c.xml update":   "liquibase update",
		"liquibase rollback-count --count=1":                     "liquibase rollback-count",
		"migrate -path db -database postgres://u:p@db/shop up 2": "migrate up",
		"goose -dir db mysql app:hunter2@tcp(db:3306)/shop up":   "goose up",
		"/usr/local/bin/dbmate --url postgres://u:p@db/shop up":  "dbmate up",
		"atlas migrate apply --url postgres://u:p@db/shop":       "atlas migrate apply",
		"atlas schema apply --auto-approve":                      "atlas schema apply",
		"poetry run alembic -c a.ini upgrade head":               "alembic upgrade",
		"python -m alembic downgrade -1":                         "alembic downgrade",
		"python manage.py migrate orders":                        "manage.py migrate",
		"./manage.py migrate":                                    "manage.py migrate",
		"npx prisma@6 migrate deploy":                            "prisma migrate deploy",
		"npx prisma db push --skip-generate":                     "prisma db push",
		"npx knex migrate:latest --env production":               "knex migrate:latest",
		"npx sequelize-cli db:migrate:undo":                      "sequelize-cli db:migrate:undo",
		"npx typeorm-ts-node-commonjs migration:run -d ds.ts":    "typeorm-ts-node-commonjs migration:run",
		"bundle exec rails db:migrate":                           "rails db:migrate",
		"bin/rake db:rollback":                                   "rake db:rollback",
		"php artisan migrate --force":                            "artisan migrate",
		"sqlx migrate run --source m":                            "sqlx migrate run",
		"dotnet ef database update":                              "ef database update",
		"kubectl exec deploy/api -- flyway migrate":              "flyway migrate",
	} {
		s := Sniff(strings.Fields(command))
		if s.Kind != "schema_change" || s.Source != "generic" || s.Title != title {
			t.Errorf("%s: %+v, want %q", command, s, title)
		}
	}
	for _, command := range []string{
		"flyway info", "flyway", "liquibase update-sql", "liquibase status", "migrate version", "goose status", "atlas migrate lint",
		"atlas schema apply --dry-run", "alembic upgrade head --sql", "alembic current", "manage.py migrate --plan", "manage.py makemigrations",
		"prisma migrate dev", "knex migrate:list", "rails db:migrate:status", "artisan migrate --pretend", "sqlx migrate run --dry-run",
		"dotnet ef migrations add Orders", "flyway -dryRunOutput=out.sql migrate", "kubectl rollout restart deploy/migrate",
	} {
		if s := Sniff(strings.Fields(command)); s.Kind != "manual" {
			t.Errorf("%s changes no schema, but is a %s", command, s.Kind)
		}
	}
}

// The files are what the tools wrote to stdout and stderr against real databases.
func TestReadMigrations(t *testing.T) {
	orders := "20240102000001_add_orders"
	tests := map[string]struct {
		command string
		want    migrated
	}{
		"flyway-applied":       {"flyway migrate", migrated{names: []string{"1 - init", "2 - add orders"}}},
		"flyway-nothing":       {"flyway migrate", migrated{nothing: true}},
		"flyway-failed":        {"flyway migrate", migrated{failed: "4 - broken"}},
		"flyway-repeatable":    {"flyway migrate", migrated{names: []string{"report views"}}},
		"mvn-applied":          {"mvn flyway:migrate", migrated{names: []string{"1 - init", "2 - add orders"}}},
		"mvn-nothing":          {"mvn flyway:migrate", migrated{nothing: true}},
		"mvn-failed":           {"mvn flyway:migrate", migrated{failed: "4 - broken"}},
		"gradle-applied":       {"gradle flywayMigrate", migrated{names: []string{"1 - init", "2 - add orders"}}},
		"gradle-nothing":       {"gradle flywayMigrate", migrated{nothing: true}},
		"liquibase-applied":    {"liquibase update", migrated{names: []string{"changelog.sql::1::ann", "changelog.sql::add-orders::ann"}}},
		"liquibase-nothing":    {"liquibase update", migrated{nothing: true}},
		"liquibase-failed":     {"liquibase update", migrated{failed: "changelog.sql::4::ann"}},
		"migrate-applied":      {"migrate up", migrated{names: []string{"1 init", "2 add_orders"}}},
		"migrate-nothing":      {"migrate up", migrated{nothing: true}},
		"migrate-failed":       {"migrate up", migrated{}},
		"goose-applied":        {"goose up", migrated{names: []string{"20240101000001_init.sql", orders + ".sql"}}},
		"goose-nothing":        {"goose up", migrated{nothing: true}},
		"goose-down":           {"goose down", migrated{names: []string{orders + ".sql"}}},
		"goose-failed":         {"goose up", migrated{failed: "20240104000001_broken.sql"}},
		"dbmate-applied":       {"dbmate up", migrated{names: []string{"20240101000001_init.sql", orders + ".sql"}}},
		"dbmate-nothing":       {"dbmate up", migrated{nothing: true}},
		"dbmate-dump":          {"dbmate up", migrated{nothing: true}},
		"dbmate-down":          {"dbmate rollback", migrated{names: []string{"20240103000001_items.sql"}}},
		"dbmate-failed":        {"dbmate up", migrated{failed: "20240104000001_broken.sql"}},
		"atlas-applied":        {"atlas migrate apply", migrated{names: []string{"20240101000001", "20240102000001"}}},
		"atlas-nothing":        {"atlas migrate apply", migrated{nothing: true}},
		"atlas-failed":         {"atlas migrate apply", migrated{failed: "20240104000001"}},
		"atlas-down":           {"atlas migrate down", migrated{names: []string{"20240102000001"}}},
		"atlas-schema-applied": {"atlas schema apply", migrated{names: []string{`create "a" table`, `create "b" table`}}},
		"atlas-schema-nothing": {"atlas schema apply", migrated{nothing: true}},
		"alembic-applied":      {"alembic upgrade", migrated{names: []string{"1a2b3c4d5e6f init", "2b3c4d5e6f7a add orders"}}},
		"alembic-nothing":      {"alembic upgrade", migrated{nothing: true}},
		"alembic-down":         {"alembic downgrade", migrated{names: []string{"2b3c4d5e6f7a add orders"}}},
		"alembic-failed":       {"alembic upgrade", migrated{failed: "4d5e6f7a8b9c broken"}},
		"django-nothing":       {"manage.py migrate", migrated{nothing: true}},
		"django-down":          {"manage.py migrate", migrated{names: []string{"orders.0001_items"}}},
		"django-failed":        {"manage.py migrate", migrated{failed: "orders.0002_broken"}},
		"prisma-applied":       {"prisma migrate deploy", migrated{names: []string{"20240101000001_init", orders}}},
		"prisma-nothing":       {"prisma migrate deploy", migrated{nothing: true}},
		"prisma-failed":        {"prisma migrate deploy", migrated{failed: "20240104000001_broken"}},
		"prisma-push-applied":  {"prisma db push", migrated{}},
		"prisma-push-nothing":  {"prisma db push", migrated{nothing: true}},
		"knex-applied":         {"knex migrate:latest", migrated{count: 2}},
		"knex-nothing":         {"knex migrate:latest", migrated{nothing: true}},
		"knex-down":            {"knex migrate:rollback", migrated{count: 2}},
		"knex-down-nothing":    {"knex migrate:rollback", migrated{nothing: true}},
		"knex-failed":          {"knex migrate:latest", migrated{failed: "20240104000001_broken.js"}},
		"sequelize-applied":    {"sequelize db:migrate", migrated{names: []string{"20240101000001-init", "20240102000001-add-orders"}}},
		"sequelize-nothing":    {"sequelize db:migrate", migrated{nothing: true}},
		"sequelize-down":       {"sequelize db:migrate:undo", migrated{names: []string{"20240102000001-add-orders"}}},
		"sequelize-failed":     {"sequelize db:migrate", migrated{failed: "20240104000001-broken"}},
		"typeorm-applied":      {"typeorm migration:run", migrated{names: []string{"Init1704067200001", "AddOrders1704153600001"}}},
		"typeorm-nothing":      {"typeorm migration:run", migrated{nothing: true}},
		"typeorm-down":         {"typeorm migration:revert", migrated{names: []string{"AddOrders1704153600001"}}},
		"typeorm-failed":       {"typeorm migration:run", migrated{failed: "Broken1704326400001"}},
		"rails-applied":        {"rails db:migrate", migrated{names: []string{"20240101000001 InitShop", "20240102000001 AddOrders"}}},
		"rails-nothing":        {"rails db:migrate", migrated{nothing: true}},
		"rails-down":           {"rails db:rollback", migrated{names: []string{"20240102000001 AddOrders"}}},
		"rails-failed":         {"rails db:migrate", migrated{failed: "20240104000001 Broken"}},
		"laravel-applied":      {"artisan migrate", migrated{names: []string{"2024_01_01_000001_init", "2024_01_02_000001_add_orders"}}},
		"laravel-nothing":      {"artisan migrate", migrated{nothing: true}},
		"laravel-down":         {"artisan migrate:rollback", migrated{names: []string{"2024_01_02_000001_add_orders"}}},
		"laravel-failed":       {"artisan migrate", migrated{failed: "2024_01_04_000001_broken"}},
		"sqlx-applied":         {"sqlx migrate run", migrated{names: []string{"20240101000001 init", "20240102000001 add orders"}}},
		"sqlx-nothing":         {"sqlx migrate run", migrated{nothing: true}},
		"sqlx-down":            {"sqlx migrate revert", migrated{names: []string{"20240101000001 init"}}},
		"sqlx-down-nothing":    {"sqlx migrate revert", migrated{nothing: true}},
		"sqlx-failed":          {"sqlx migrate run", migrated{failed: "20240104000001"}},
		"ef-applied":           {"dotnet ef database update", migrated{names: []string{"20261227152419_Init", "20261227152424_AddOrders"}}},
		"ef-nothing":           {"dotnet ef database update", migrated{nothing: true}},
		"ef-down":              {"dotnet ef database update", migrated{names: []string{"20261227152424_AddOrders"}}},
		"ef-failed":            {"dotnet ef database update", migrated{}},
	}
	files, err := filepath.Glob("../../testdata/migrations/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatal("no fixtures", err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".txt")
		t.Run(name, func(t *testing.T) {
			out, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if name == "django-applied" {
				got := read(t, "manage.py migrate", out).result(true)
				if len(got.names) != 18 || got.names[0] != "contenttypes.0001_initial" || got.names[17] != "sessions.0001_initial" {
					t.Errorf("%+v", got)
				}
				return
			}
			tt, ok := tests[name]
			if !ok {
				t.Fatal("no expectation")
			}
			if name == "ef-failed" {
				tt.want.failed = strings.Split(string(out), "'")[1]
			}
			if got := read(t, tt.command, out).result(!strings.HasSuffix(name, "-failed")); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

// read has a tool's output arrive in pieces of one byte.
func read(t *testing.T, command string, out []byte) *migrationLog {
	t.Helper()
	log := &migrationLog{tool: Sniff(strings.Fields(command)).tool}
	if log.tool == nil {
		t.Fatalf("%s: unknown", command)
	}
	w := &lineWriter{line: func(line string) { log.read(line, true) }}
	if _, err := io.Copy(w, iotest.OneByteReader(bytes.NewReader(out))); err != nil {
		t.Fatal(err)
	}
	w.flush()
	return log
}

// fake puts a program in the PATH that writes what is in a file, and ends with a code.
func fake(t *testing.T, program, stdout, script string) {
	t.Helper()
	dir := t.TempDir()
	file, err := filepath.Abs("../../testdata/migrations/" + stdout + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, program), []byte("#!/bin/sh\ncat "+file+"\n"+script+"\n"), 0o755); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestRunMigrations(t *testing.T) {
	tests := []struct {
		name, program, output, script string
		args, title                   string
		opts                          Options
		kind                          model.Kind
		changed                       []string
		reason                        string
	}{
		{
			name: "applied", program: "goose", output: "goose-applied",
			args: "-dir db mysql app:hunter2@tcp(db:3306)/shop up", title: "goose up: 20240101000001_init.sql, 20240102000001_add_orders.sql",
			kind: model.KindSchemaChange, changed: []string{"20240101000001_init.sql", "20240102000001_add_orders.sql"},
		},
		{
			name: "many", program: "manage.py", output: "django-applied", args: "migrate", opts: Options{Title: "shop tables"},
			title: "shop tables: 18 migrations, contenttypes.0001_initial to sessions.0001_initial", kind: model.KindSchemaChange,
		},
		{
			name: "without names", program: "knex", output: "knex-applied", args: "migrate:latest",
			title: "knex migrate:latest: 2 migrations", kind: model.KindSchemaChange,
		},
		{
			name: "nothing", program: "flyway", output: "flyway-nothing", args: "-password=hunter2 migrate",
			title: "flyway migrate: nothing to do", kind: model.KindReconcile,
		},
		{
			name: "failed", program: "flyway", output: "flyway-failed", script: "exit 1", args: "-password=hunter2 migrate",
			title: "flyway migrate: 4 - broken", kind: model.KindSchemaChange, reason: "It failed at 4 - broken and ended with exit code 1.",
		},
		{
			name: "failed before it began", program: "flyway", output: "flyway-nothing", script: "exit 1", args: "migrate",
			title: "flyway migrate", kind: model.KindSchemaChange, reason: "It ended with exit code 1.",
		},
		{
			name: "failed after the last one", program: "dbmate", output: "dbmate-applied", script: "exit 2", args: "up",
			title: "dbmate up", kind: model.KindSchemaChange, reason: "It ended with exit code 2.",
		},
		{
			name: "words that aren't known", program: "flyway", output: "goose-applied", args: "migrate",
			title: "flyway migrate", kind: model.KindSchemaChange,
		},
		{
			name: "a tool that asks", program: "atlas", output: "atlas-schema-applied", args: "schema apply",
			title: "atlas schema apply", kind: model.KindSchemaChange,
		},
		{
			name: "only the kind is known", program: "psql", output: "goose-applied", args: "-f 0042.sql", opts: Options{Kind: "schema_change"},
			title: "psql -f 0042.sql", kind: model.KindSchemaChange,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, st := newTestBackend(t)
			fake(t, tt.program, tt.output, tt.script)
			tt.opts.Env = "prod"
			var out, errs bytes.Buffer
			Run(t.Context(), c, tt.opts, append([]string{tt.program}, strings.Fields(tt.args)...), &out, &errs)

			said, err := os.ReadFile("../../testdata/migrations/" + tt.output + ".txt")
			if err != nil {
				t.Fatal(err)
			}
			if out.String() != string(said) || errs.Len() > 0 {
				t.Errorf("the output is another: %q, %q", out.String(), errs.String())
			}
			listed, _, err := st.ListEvents(t.Context(), store.Filter{})
			if err != nil {
				t.Fatal(err)
			}
			if hidden := tt.kind == model.KindReconcile; hidden != (len(listed) == 0) {
				t.Errorf("%d events in the list", len(listed))
			}
			events, _, err := st.ListEvents(t.Context(), store.Filter{Kinds: []string{string(tt.kind)}})
			if err != nil || len(events) != 1 {
				t.Fatalf("%d events (%v)", len(events), err)
			}
			e := events[0]
			if e.Title != tt.title || strings.Contains(e.Title+e.Payload+e.Facts, "hunter2") {
				t.Errorf("title %q, payload %s", e.Title, e.Payload)
			}
			r, err := query.AboutEvent(t.Context(), st, nil, nil, e)
			if err != nil {
				t.Fatal(err)
			}
			if r.Reason != tt.reason || tt.changed != nil && !reflect.DeepEqual(r.Changed, tt.changed) {
				t.Errorf("reason %q, changed %q", r.Reason, r.Changed)
			}
		})
	}
}

// Rails says nothing about migrations if it is told so.
func TestHushedRails(t *testing.T) {
	log := migrationLog{tool: Sniff([]string{"rails", "db:migrate"}).tool}
	log.read("warning: something is deprecated", false)
	if got := log.result(true); !got.nothing {
		t.Errorf("a warning makes it %+v", got)
	}
	log.args = []string{"db:migrate", "VERBOSE=false"}
	if log.result(true).nothing {
		t.Error("nothing to do, although nobody knows")
	}
	log.args = nil
	t.Setenv("VERBOSE", "false")
	if log.result(true).nothing {
		t.Error("nothing to do, although nobody knows")
	}
}

// What a command leaves running holds its output open.
func TestRunLeavesSomethingBehind(t *testing.T) {
	defer func(d time.Duration) { outputDelay = d }(outputDelay)
	outputDelay = 100 * time.Millisecond
	c, st := newTestBackend(t)
	fake(t, "goose", "goose-applied", "sleep 20 &")
	var out, errs bytes.Buffer
	start := time.Now()
	if code := Run(t.Context(), c, Options{}, []string{"goose", "up"}, &out, &errs); code != 0 || time.Since(start) > 10*time.Second {
		t.Errorf("exit code %d after %s", code, time.Since(start))
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil || len(events) != 1 || events[0].Status != model.StatusSucceeded {
		t.Errorf("%+v (%v)", events, err)
	}
}

// The tools that write to stderr are read as well, and it stays stderr.
func TestRunMigrationsOnStderr(t *testing.T) {
	c, st := newTestBackend(t)
	fake(t, "goose", "goose-applied", "")
	var out, errs bytes.Buffer
	path, err := exec.LookPath("goose")
	if err != nil {
		t.Fatal(err)
	}
	loud := filepath.Join(t.TempDir(), "goose")
	if err := os.WriteFile(loud, []byte("#!/bin/sh\nexec "+path+" 1>&2\n"), 0o755); err != nil { //nolint:gosec // it has to run
		t.Fatal(err)
	}
	Run(t.Context(), c, Options{}, []string{loud, "up"}, &out, &errs)
	if out.Len() > 0 || !strings.Contains(errs.String(), "add_orders") {
		t.Errorf("stdout %q, stderr %q", out.String(), errs.String())
	}
	events, _, err := st.ListEvents(t.Context(), store.Filter{})
	if err != nil || len(events) != 1 || !strings.Contains(events[0].Title, "add_orders") {
		t.Errorf("%+v (%v)", events, err)
	}
}

func TestOddOutput(t *testing.T) {
	log := &migrationLog{tool: Sniff([]string{"dbmate", "up"}).tool}
	log.read("Migrated by other words", true)
	if got := log.result(true); got.nothing {
		t.Error("nothing to do, although it said something unknown")
	}

	log = &migrationLog{tool: Sniff([]string{"migrate", "up"}).tool}
	w := &lineWriter{line: func(line string) { log.read(line, false) }}
	for _, s := range []string{"\x1b[32m1/u init\x1b[0m (1ms)\r\n", "2/u a", "dd (2ms)"} { // Windows, colors, no last line end
		if _, err := w.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	w.flush()
	if got := log.result(true); !reflect.DeepEqual(got.names, []string{"1 init", "2 add"}) {
		t.Errorf("%q", got.names)
	}

	many := migrated{names: slices.Repeat([]string{"x"}, 130)}
	if got := many.changes(); len(got) != 101 || got[100] != "and 30 more" || len(many.names) != 130 {
		t.Errorf("%d names, the last is %q", len(got), got[len(got)-1])
	}
}

// A container that is started again and again, each with a wtc wrap of its own.
func TestRunFailsAgain(t *testing.T) {
	c, st := newTestBackend(t)
	dir := t.TempDir()
	goose := filepath.Join(dir, "goose")
	run := func(script string) {
		t.Helper()
		if err := os.WriteFile(goose, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil { //nolint:gosec // must be executable
			t.Fatal(err)
		}
		Run(t.Context(), c, Options{Env: "prod", Service: "orders"}, []string{goose, "up"}, io.Discard, io.Discard)
	}
	for range 3 {
		run("exit 1")
	}
	if e := onlyEvent(t, st); e.Title != "goose up, 3 times" || e.Status != model.StatusFailed || !strings.Contains(e.Payload, `"run":"goose up"`) {
		t.Errorf("%+v", e)
	}
	run("exit 0")
	if events, _, err := st.ListEvents(t.Context(), store.Filter{}); err != nil || len(events) != 2 || events[0].Status != model.StatusSucceeded {
		t.Errorf("%+v, %v", events, err)
	}
}
