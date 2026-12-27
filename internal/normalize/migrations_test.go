package normalize

import (
	"slices"
	"strings"
	"testing"
)

func TestMigrationFiles(t *testing.T) {
	none := []string{}
	tests := []struct {
		name  string
		files []string
		want  []string
	}{
		{"flyway", []string{"src/main/resources/db/migration/V42__add_orders.sql", "src/main/java/db/migration/V43__Fill.java", "sql/R__views.sql"}, []string{"R__views", "V42__add_orders", "V43__Fill"}},
		{"flyway by year", []string{"db/migration/2026/V7_1__a.sql", "db/migration/2026/V7_2__b.sql"}, []string{"V7_1__a", "V7_2__b"}},
		{"liquibase", []string{"src/main/resources/db/changelog/orders.xml", "liquibase/users.yaml", "config/db.changelog-1.2.sql"}, []string{"db.changelog-1.2", "orders", "users"}},
		{"golang-migrate", []string{"store/sql/7_orders.up.sql", "store/sql/7_orders.down.sql"}, []string{"7_orders"}},
		{"a way back that was added later", []string{"store/sql/7_orders.down.sql"}, []string{"7_orders"}},
		{"goose, dbmate, atlas, sqlx", []string{"migrations/20260102150405_add_orders.sql", "db/migrations/00002_fill.go", "migrations/atlas.sum"}, []string{"00002_fill", "20260102150405_add_orders"}},
		{"alembic", []string{"alembic/versions/ae1027a6acf2_orders.py", "migrations/versions/ffabcdefabcd_users.py", "alembic/env.py"}, []string{"ae1027a6acf2_orders", "ffabcdefabcd_users"}},
		{"django", []string{"shop/orders/migrations/0002_total.py", "shop/orders/migrations/__init__.py", "shop/orders/models.py"}, []string{"0002_total"}},
		{"prisma", []string{"prisma/migrations/20260102150405_init/migration.sql", "prisma/migrations/migration_lock.toml", "prisma/schema.prisma"}, []string{"20260102150405_init"}},
		{"diesel", []string{"migrations/2026-01-02-150405_orders/up.sql", "migrations/2026-01-02-150405_orders/down.sql"}, []string{"2026-01-02-150405_orders"}},
		{"drizzle", []string{"drizzle/0003_orders.sql", "drizzle/meta/0003_snapshot.json", "drizzle/meta/_journal.json"}, []string{"0003_orders"}},
		{"knex, sequelize", []string{"migrations/20260102150405_orders.js", "src/db/migrations/20260102150405-users.ts"}, []string{"20260102150405-users", "20260102150405_orders"}},
		{"typeorm", []string{"src/migration/1700000000000-Orders.ts", "src/migration/index.ts"}, []string{"1700000000000-Orders"}},
		{"mikro-orm", []string{"src/migrations/Migration20260102150405.ts"}, []string{"Migration20260102150405"}},
		{"rails", []string{"db/migrate/20260102150405_add_orders.rb", "db/schema.rb"}, []string{"20260102150405_add_orders"}},
		{"laravel", []string{"database/migrations/2026_01_02_150405_create_orders.php"}, []string{"2026_01_02_150405_create_orders"}},
		{"doctrine", []string{"migrations/Version20260102150405.php"}, []string{"Version20260102150405"}},
		{"entity framework", []string{"Data/Migrations/20260102150405_Init.cs", "Data/Migrations/20260102150405_Init.Designer.cs", "Data/Migrations/ShopContextModelSnapshot.cs"}, []string{"20260102150405_Init"}},
		{"ecto", []string{"priv/repo/migrations/20260102150405_orders.exs"}, []string{"20260102150405_orders"}},
		{"sea-orm", []string{"migration/src/m20260102_150405_orders.rs", "migration/src/lib.rs"}, []string{"m20260102_150405_orders"}},
		{"one for every database", []string{"store/migrations/sqlite/0042_jobs.sql", "store/migrations/postgres/0042_jobs.sql"}, []string{"0042_jobs"}},

		{"the code that runs them", []string{"internal/migrate/migrate.go", "src/migrations/runner.ts", "cmd/migration.go", "migrations_test.go"}, none},
		{"of other things", []string{"docs/migrations/2.0.md", "k8s/migrations/01-job.yaml", "changelog/123.yml", "CHANGELOG.md", "changelog.json"}, none},
		{"those of tests", []string{"testdata/migrations/0001_a.sql", "src/test/resources/db/migration/V1__a.sql", "node_modules/x/migrations/1_a.js", "tests/fixtures/0001_a.up.sql"}, none},
		{"queries", []string{"sql/orders.sql", "queries/2026.sql"}, none},
		{"no files", nil, none},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var builtin *MigrationFiles
			if got := builtin.In(tt.files); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestOwnMigrationFiles(t *testing.T) {
	own, err := NewMigrationFiles([]string{"schema/**.sql", "tests/seed/*.sql", "!legacy/**"})
	if err != nil {
		t.Fatal(err)
	}
	files := []string{"schema/orders.sql", "schema/v2/users.sql", "tests/seed/a.sql", "legacy/migrations/0001_a.sql", "legacy/b.sql", "migrations/0002_c.sql", "schema/notes.md"}
	if got, want := own.In(files), []string{"0002_c", "a", "orders", "users"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, bad := range []string{"", "!"} {
		if _, err := NewMigrationFiles([]string{"a/**", bad}); err == nil || !strings.Contains(err.Error(), "migration_files[1]") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
