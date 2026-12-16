package migration

import (
	"testing"
	"testing/fstest"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		name    string
		want    int64
		wantErr bool
	}{
		{"000001_initial_schema.up.sql", 1, false},
		{"000012_add_rooms.up.sql", 12, false},
		{"123456_big.up.sql", 123456, false},
		{"nounderscore.up.sql", 0, true},
		{"_leading.up.sql", 0, true},
		{"000000_zero.up.sql", 0, true},
		{"abc_bad.up.sql", 0, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseVersion(tc.name)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseVersion(%q) succeeded, want error", tc.name)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseVersion(%q) error: %v", tc.name, err)
			}
			if got != tc.want {
				t.Errorf("parseVersion(%q) = %d, want %d", tc.name, got, tc.want)
			}
		})
	}
}

func TestLoadSortsAndSkipsNonMigrations(t *testing.T) {
	fsys := fstest.MapFS{
		"000002_second.up.sql":    {Data: []byte("SELECT 2;")},
		"000001_first.up.sql":     {Data: []byte("SELECT 1;")},
		"000003_third.up.sql":     {Data: []byte("SELECT 3;")},
		"README.md":               {Data: []byte("not a migration")},
		"000004_ignored.down.sql": {Data: []byte("SELECT 4;")},
	}

	got, err := load(fsys)
	if err != nil {
		t.Fatalf("load error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("loaded %d migrations, want 3", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].version >= got[i].version {
			t.Fatalf("migrations not sorted: %d then %d", got[i-1].version, got[i].version)
		}
	}
	if got[0].version != 1 || got[2].version != 3 {
		t.Errorf("unexpected versions: %+v", got)
	}
}

func TestLoadRejectsDuplicateVersions(t *testing.T) {
	fsys := fstest.MapFS{
		"000001_first.up.sql":     {Data: []byte("SELECT 1;")},
		"000001_duplicate.up.sql": {Data: []byte("SELECT 2;")},
	}

	if _, err := load(fsys); err == nil {
		t.Fatal("load succeeded, want duplicate version error")
	}
}

func TestLoadRequiresAtLeastOneMigration(t *testing.T) {
	fsys := fstest.MapFS{
		"README.md": {Data: []byte("nothing here")},
	}

	if _, err := load(fsys); err == nil {
		t.Fatal("load succeeded, want error for empty migration set")
	}
}
