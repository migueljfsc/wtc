package normalize

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// MigrationFiles tells the files that change a database's schema from others, by where
// the usual tools want them. A nil one knows these only, and globs add to them or, with a
// "!" in front, take some out.
type MigrationFiles struct{ also, never []*regexp.Regexp }

// NewMigrationFiles compiles the globs of migration_files; the first bad one is an error.
func NewMigrationFiles(globs []string) (*MigrationFiles, error) {
	out := &MigrationFiles{}
	for i, glob := range globs {
		glob, not := strings.CutPrefix(glob, "!")
		if glob == "" {
			return nil, fmt.Errorf("migration_files[%d]: %w", i, errors.New("names no files"))
		}
		re, err := CompileGlob(glob)
		if err != nil {
			return nil, fmt.Errorf("migration_files[%d]: %w", i, err)
		}
		if not {
			out.never = append(out.never, re)
		} else {
			out.also = append(out.also, re)
		}
	}
	return out, nil
}

// hints are parts of paths, one of which is in whatever the expressions below can match.
// Most files have none, and looking for these takes a fraction of the time.
var hints = []string{"migrat", "alembic/", "drizzle/", "changelog", "liquibase/", "__", ".up.", ".down."}

var (
	// Where tools look for numbered files or, like Prisma and Diesel, for numbered folders.
	migrationFolder = regexp.MustCompile(`(?i)(?:^|/)(?:migrations?|migrate|alembic/versions|drizzle)/`)
	// The number is a count, a date or, with Alembic, a hash. Without one it's the code that
	// runs migrations, or a lock file.
	numbered      = regexp.MustCompile(`(?i)^(?:(?:[VUBm]|Version|Migration_?)?\d|[0-9a-f]{12}_)`)
	migrationCode = regexp.MustCompile(`(?i)\.(?:sql|cql|cypher|surql|py|rb|php|[cm]?[jt]s|go|java|kt|groovy|scala|cs|vb|fs|exs?|rs)$`)

	// Names that only migrations have, in any folder: those of Flyway, of golang-migrate and
	// of Liquibase.
	migrationName = regexp.MustCompile(`(?i)(?:^|/)(?:[VUB]\d[\d._]*__[^/]+\.(?:sql|java|kt)|R__[^/]+\.(?:sql|java|kt)|[^/]+\.(?:up|down)\.sql|` +
		`(?:db/changelog|liquibase)/.+\.(?:xml|ya?ml|json|sql)|db\.changelog[^/]*\.(?:xml|ya?ml|json|sql))$`)

	notDeployed = regexp.MustCompile(`(?i)(?:^|/)(?:testdata|tests?|__tests__|fixtures|node_modules|vendor)/`)
	// What tools put behind the name of a migration that consists of several files.
	migrationPart = regexp.MustCompile(`(?i)\.(?:up|down|designer)$`)
)

// In returns the names of the migrations among files, sorted. One that consists of
// several files is there once.
func (m *MigrationFiles) In(files []string) []string {
	names := []string{}
	for _, f := range files {
		if name := m.name(f); name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// name is what a file's migration is called, or "" when it belongs to none.
func (m *MigrationFiles) name(file string) string {
	lower := strings.ToLower(file)
	likely := slices.ContainsFunc(hints, func(h string) bool { return strings.Contains(lower, h) })
	if !likely && (m == nil || len(m.also) == 0) {
		return ""
	}
	matches := func(globs []*regexp.Regexp) bool {
		return slices.ContainsFunc(globs, func(re *regexp.Regexp) bool { return re.MatchString(file) })
	}
	base := path.Base(file)
	base = migrationPart.ReplaceAllString(strings.TrimSuffix(base, path.Ext(base)), "")
	switch {
	case m != nil && matches(m.never):
		return ""
	case m != nil && matches(m.also):
		return base
	case notDeployed.MatchString(file):
		return ""
	case migrationName.MatchString(file):
		return base
	}
	in := migrationFolder.FindStringIndex(file)
	if in == nil || !migrationCode.MatchString(file) {
		return ""
	}
	if numbered.MatchString(base) {
		return base
	}
	for folder := path.Dir(file[in[1]:]); folder != "."; folder = path.Dir(folder) {
		if name := path.Base(folder); numbered.MatchString(name) {
			return name
		}
	}
	return ""
}
