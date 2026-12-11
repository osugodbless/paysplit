package migrations

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var migrationName = regexp.MustCompile(`^(\d{6})_[a-z0-9]+(?:_[a-z0-9]+)*\.(up|down)\.sql$`)

// dbGeneratedID matches database-side UUID generation, which the repo
// forbids: IDs are generated in Go.
var dbGeneratedID = regexp.MustCompile(`(?i)gen_random_uuid|uuid_generate_`)

// TestMigrationFiles checks every embedded file against the rules in
// README.md. With no migrations yet, it checks that nothing stray is there.
func TestMigrationFiles(t *testing.T) {
	t.Parallel()
	entries, err := fs.ReadDir(FS, ".")
	if err != nil {
		t.Fatal(err)
	}

	ups, downs := map[int]string{}, map[int]string{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".go") || name == "README.md" {
			continue
		}
		m := migrationName.FindStringSubmatch(name)
		if m == nil {
			t.Errorf("%s: not a migration name (NNNN_name.up.sql or NNNN_name.down.sql); the migrator would silently skip it", name)
			continue
		}
		var version int
		_, _ = fmt.Sscanf(m[1], "%d", &version)
		byDir := ups
		if m[2] == "down" {
			byDir = downs
		}
		if prev, dup := byDir[version]; dup {
			t.Errorf("version %06d has two %s files: %s and %s", version, m[2], prev, name)
		}
		byDir[version] = name

		body, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(body)) == "" {
			t.Errorf("%s is empty", name)
		}
		if dbGeneratedID.Match(body) {
			t.Errorf("%s generates IDs in the database; generate them in Go with google/uuid", name)
		}
	}

	for v, up := range ups {
		if _, ok := downs[v]; !ok {
			t.Errorf("%s has no down migration", up)
		}
	}
	for v, down := range downs {
		if _, ok := ups[v]; !ok {
			t.Errorf("%s has no up migration", down)
		}
	}
	for v := 1; v <= len(ups); v++ {
		if _, ok := ups[v]; !ok {
			t.Errorf("versions must run 000001 to %06d with no gap; %06d is missing", len(ups), v)
		}
	}
}
