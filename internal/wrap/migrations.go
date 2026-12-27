package wrap

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// migrator is a tool that changes the schema of a database, and how it says what it did.
// The files in testdata/migrations are what each of them wrote.
type migrator struct {
	programs []string
	commands []string // those that change a schema
	goals    []string // of its plugin for Maven or Gradle

	ran     *regexp.Regexp // names a migration that it begins or has finished
	count   *regexp.Regexp // says how many it ran, if it doesn't name them
	done    *regexp.Regexp // the one that it began is finished
	failed  *regexp.Regexp // names the one that failed; nil: the one that it began last
	nothing *regexp.Regexp // there was nothing to do

	silent  bool   // there was nothing to do if it only writes lines like nothing, or none
	hush    string // setting that keeps it from writing about migrations as well
	unasked string // flag without which it asks, for which it needs the terminal
}

var migrators = []*migrator{
	{
		programs: []string{"flyway"},
		commands: []string{"migrate", "undo"},
		goals:    []string{"flyway:migrate", "flyway:undo", "flywayMigrate", "flywayUndo"},
		ran:      regexp.MustCompile(`Migrating schema .+ (?:to version|with repeatable migration) "(.+?)"`),
		failed:   regexp.MustCompile(`Migration of schema .+ "([^"]+)" failed`),
		nothing:  regexp.MustCompile(`No migration necessary`),
	},
	{
		programs: []string{"liquibase"},
		commands: []string{
			"update", "update-count", "update-to-tag", "update-one-changeset", "updateCount", "updateToTag",
			"rollback", "rollback-count", "rollback-to-date", "rollback-one-changeset", "rollback-one-update", "rollbackCount", "rollbackToDate",
		},
		goals:   []string{"liquibase:update", "liquibase:rollback"},
		ran:     regexp.MustCompile(`^(?:Running|Rolling Back) Changeset: (.+)$`),
		failed:  regexp.MustCompile(`failed for changeset (.+?):$`),
		nothing: regexp.MustCompile(`no changesets to execute`),
	},
	{ // golang-migrate
		programs: []string{"migrate"},
		commands: []string{"up", "down", "goto", "drop"},
		ran:      regexp.MustCompile(`^(\d+)/[ud] (.+) \(.+\)$`),
		failed:   regexp.MustCompile(`^error: `), // names none
		nothing:  regexp.MustCompile(`^no change$`),
	},
	{
		programs: []string{"goose"},
		commands: []string{"up", "up-by-one", "up-to", "down", "down-to", "redo", "reset"},
		ran:      regexp.MustCompile(`\bOK\s+(\S+) \(.+\)$`),
		failed:   regexp.MustCompile(`ERROR (\S+): `),
		nothing:  regexp.MustCompile(`no migrations to run`),
	},
	{
		programs: []string{"dbmate"},
		commands: []string{"up", "migrate", "rollback", "down"},
		ran:      regexp.MustCompile(`^(?:Applying|Rolling back): (\S+)`),
		done:     regexp.MustCompile(`^(?:Applied|Rolled back): `),
		nothing:  regexp.MustCompile(`^(?:Writing: |Waiting for database)`),
		silent:   true,
	},
	{
		programs: []string{"atlas"},
		commands: []string{"migrate apply", "migrate down"},
		ran:      regexp.MustCompile(`^\s+-- (?:migrating|reverting) version (\S+)`),
		failed:   regexp.MustCompile(` from version "(\S+?)"`),
		nothing:  regexp.MustCompile(`^No migration files to execute`),
	},
	{
		programs: []string{"atlas"},
		commands: []string{"schema apply"},
		ran:      regexp.MustCompile(`^\s+-- ([a-z]+ .*"[^:]*)$`), // with a colon, it is only the plan
		done:     regexp.MustCompile(`^\s+-- ok \(`),
		nothing:  regexp.MustCompile(`^Schema is synced`),
		unasked:  "--auto-approve",
	},
	{
		programs: []string{"alembic"},
		commands: []string{"upgrade", "downgrade"},
		ran:      regexp.MustCompile(`Running (?:upgrade .*?-> (\w+)|downgrade (\w+) -> .*?), (.*)$`),
		nothing:  regexp.MustCompile(`Context impl `), // and nothing about migrations after it
	},
	{ // Django
		programs: []string{"manage.py", "django-admin"},
		commands: []string{"migrate"},
		ran:      regexp.MustCompile(`^\s*(?:Applying|Unapplying) (\S+?)\.\.\.`),
		done:     regexp.MustCompile(`\.\.\. (?:OK|FAKED)$`),
		nothing:  regexp.MustCompile(`No migrations to apply`),
	},
	{
		programs: []string{"prisma"},
		commands: []string{"migrate deploy"},
		ran:      regexp.MustCompile("^Applying migration `(.+)`$"),
		failed:   regexp.MustCompile(`^Migration name: (.+)$`),
		nothing:  regexp.MustCompile(`^No pending migrations to apply`),
	},
	{
		programs: []string{"prisma"},
		commands: []string{"db push"},
		nothing:  regexp.MustCompile(`already in sync`),
	},
	{
		programs: []string{"knex"},
		commands: []string{"migrate:latest", "migrate:up", "migrate:down", "migrate:rollback"},
		count:    regexp.MustCompile(`^Batch \d+ (?:run|rolled back): (\d+) migrations`),
		failed:   regexp.MustCompile(`^migration file "(.+)" failed`),
		nothing:  regexp.MustCompile(`^Already (?:up to date|at the base migration)`),
	},
	{
		programs: []string{"sequelize", "sequelize-cli"},
		commands: []string{"db:migrate", "db:migrate:undo", "db:migrate:undo:all"},
		ran:      regexp.MustCompile(`^== (\S+): (?:migrating|reverting) `),
		done:     regexp.MustCompile(`^== \S+: (?:migrated|reverted) `),
		nothing:  regexp.MustCompile(`^No migrations were executed`),
	},
	{
		programs: []string{"typeorm", "typeorm-ts-node-commonjs", "typeorm-ts-node-esm"},
		commands: []string{"migration:run", "migration:revert"},
		ran:      regexp.MustCompile(`^Migration (\S+) has been (?:executed|reverted) successfully`),
		failed:   regexp.MustCompile(`^Migration "(.+?)" failed`),
		nothing:  regexp.MustCompile(`^No migrations are pending`),
	},
	{
		programs: []string{"rails", "rake"},
		commands: []string{"db:migrate", "db:migrate:up", "db:migrate:down", "db:migrate:redo", "db:rollback", "db:prepare"},
		ran:      regexp.MustCompile(`^== (\d+ \S+): (?:migrating|reverting) `),
		done:     regexp.MustCompile(`^== \d+ \S+: (?:migrated|reverted) `),
		silent:   true,
		hush:     "VERBOSE=false",
	},
	{ // Laravel
		programs: []string{"artisan"},
		commands: []string{"migrate", "migrate:rollback", "migrate:reset", "migrate:refresh", "migrate:fresh"},
		ran:      regexp.MustCompile(`^\s+(\d\S+) \.+ .*DONE$`),
		failed:   regexp.MustCompile(`^\s+(\d\S+) \.+ .*FAIL$`),
		nothing:  regexp.MustCompile(`Nothing to (?:migrate|rollback)`),
	},
	{
		programs: []string{"sqlx"},
		commands: []string{"migrate run", "migrate revert"},
		ran:      regexp.MustCompile(`^Applied (\d+)/(?:migrate|revert) (.+) \(.+\)$`),
		failed:   regexp.MustCompile(`while executing migration (\d+)`),
		nothing:  regexp.MustCompile(`^No migrations available to revert`),
		silent:   true,
	},
	{ // Entity Framework
		programs: []string{"ef", "dotnet-ef"},
		commands: []string{"database update"},
		ran:      regexp.MustCompile(`^(?:Applying|Reverting) migration '(.+)'`),
		nothing:  regexp.MustCompile(`No migrations were applied`),
	},
}

// onlyTries are the flags with which a tool changes nothing, in any of them.
var onlyTries = regexp.MustCompile(`^--?(?:dry-run|dryRunOutput|pretend|sql|plan|check|help)(?:=|$)`)

// findMigrator finds a tool that changes a schema in a command line, also behind another
// program such as npx or docker run. The command is what it is told to do, without the
// arguments: these can hold a password.
func findMigrator(args []string) (tool *migrator, command string) {
	if slices.ContainsFunc(args, onlyTries.MatchString) {
		return nil, ""
	}
	for i, arg := range args {
		program, _, _ := strings.Cut(base(arg), "@") // npx prisma@6
		image, _, _ := strings.Cut(program, ":")     // flyway/flyway:11
		for _, m := range migrators {
			for _, goal := range m.goals {
				if arg == goal || strings.HasSuffix(arg, ":"+goal) {
					return m, goal
				}
			}
			if !slices.Contains(m.programs, program) && !slices.Contains(m.programs, image) {
				continue
			}
			if c := m.command(args[i+1:]); c != "" {
				return m, image + " " + c
			}
		}
	}
	return nil, ""
}

// command returns the first of the tool's commands among its arguments.
func (m *migrator) command(args []string) string {
	for i := range args {
		for _, c := range m.commands {
			words := strings.Fields(c)
			if len(args)-i >= len(words) && slices.Equal(args[i:i+len(words)], words) {
				return c
			}
		}
	}
	return ""
}

// readable reports whether the tool's output says what it did, and may be read.
func (m *migrator) readable(args []string) bool {
	return m.unasked == "" || slices.Contains(args, m.unasked)
}

// migrated is what a tool did.
type migrated struct {
	names   []string // the migrations that ran
	count   int      // if they have no names
	failed  string   // the one that failed, if the tool said that
	nothing bool     // there was nothing to do
}

// migrationLog gathers what a tool writes about its migrations.
type migrationLog struct {
	tool *migrator
	args []string

	mu     sync.Mutex // stdout and stderr are read at the same time
	names  []string
	count  int
	open   string // began and isn't finished
	failed string
	idle   bool // it said there is nothing to do
	other  bool // it wrote something else to stdout
}

// colors are what some tools write around words even without a terminal.
var colors = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func (l *migrationLog) read(line string, stdout bool) {
	line = colors.ReplaceAllString(line, "")
	name := func(re *regexp.Regexp) (string, bool) {
		if re == nil {
			return "", false
		}
		m := re.FindStringSubmatch(line)
		if m == nil {
			return "", false
		}
		return strings.Join(strings.Fields(strings.Join(m[1:], " ")), " "), true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	known := false
	if n, ok := name(l.tool.ran); ok {
		l.names, l.open, known = append(l.names, n), n, true
	}
	if n, ok := name(l.tool.count); ok {
		var count int
		_, _ = fmt.Sscan(n, &count)
		l.count += count
		known = true
	}
	if _, ok := name(l.tool.done); ok {
		l.open, known = "", true
	}
	if n, ok := name(l.tool.failed); ok && l.failed == "" {
		l.failed, known = n, true
	}
	if _, ok := name(l.tool.nothing); ok {
		l.idle, known = true, true
	}
	l.other = l.other || stdout && !known && strings.TrimSpace(line) != ""
}

// result sums up a run. Of one that failed it only tells where: some tools undo
// everything then, after they have said that it was done.
func (l *migrationLog) result(ok bool) migrated {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case !ok && l.tool.failed != nil:
		return migrated{failed: l.failed}
	case !ok:
		return migrated{failed: l.open}
	case len(l.names) > 0 || l.count > 0:
		return migrated{names: l.names, count: l.count}
	case l.tool.silent:
		return migrated{nothing: !l.other && !l.hushed()}
	default:
		return migrated{nothing: l.idle}
	}
}

func (l *migrationLog) hushed() bool {
	name, value, ok := strings.Cut(l.tool.hush, "=")
	return ok && (os.Getenv(name) == value || slices.Contains(l.args, l.tool.hush))
}

// maxMigrations bounds how many names an event lists.
const maxMigrations = 100

// title says what ran, after the command.
func (m migrated) title(command string) string {
	what := m.failed
	switch n := max(len(m.names), m.count); {
	case m.nothing:
		what = "nothing to do"
	case n > 3 && len(m.names) == n:
		what = fmt.Sprintf("%d migrations, %s to %s", n, m.names[0], m.names[n-1])
	case len(m.names) > 0:
		what = strings.Join(m.names, ", ")
	case n == 1:
		what = "1 migration"
	case n > 0:
		what = fmt.Sprintf("%d migrations", n)
	}
	if what == "" {
		return command
	}
	return truncate(command+": "+what, maxTitleRunes)
}

// changes are the names for the event, as many as it holds.
func (m migrated) changes() []string {
	if more := len(m.names) - maxMigrations; more > 0 {
		return append(slices.Clone(m.names[:maxMigrations]), fmt.Sprintf("and %d more", more))
	}
	return m.names
}
