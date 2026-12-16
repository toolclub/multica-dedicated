package migrations

import (
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// Seeyon migrations were once cut as independent series that were merged only
// after both sides had shipped: 002–019 carry an agent/plaza series and a
// workflow series side by side, and 061–063 pair workflow migrations with
// workspace-file migrations. 096–097 overlap on workflow status, template
// revisions, chat proposals and member approval replies.
//
// The ledger keys on the full file name, so both rows are already applied in
// their respective installations and a rename would replay an existing migration.
// These collisions are therefore frozen, not fixed — this test exists to keep
// a third migration from joining an existing number, and new numbers must come
// from the end of the sequence.
var frozenSeeyonNumberCollisions = map[int]int{
	2: 2, 3: 2, 4: 2, 5: 2, 6: 2, 7: 2, 8: 2, 9: 2, 10: 2,
	11: 2, 12: 2, 13: 2, 14: 2, 15: 2, 16: 2, 17: 2, 18: 2, 19: 2,
	61: 2, 62: 2, 63: 2,
	96: 2, 97: 2,
}

var seeyonNumberPattern = regexp.MustCompile(`^seeyon_(\d{3})_`)

func TestSeeyonMigrationNumbersOnlyCollideWhereFrozen(t *testing.T) {
	// ResolveDir walks upward and lands on this package's own directory from a
	// test working directory, so read the repository migrations directory the
	// same way the other migration tests here do.
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "seeyon_*.up.sql"))
	if err != nil {
		t.Fatalf("list migrations: %v", err)
	}

	counts := make(map[int]int)
	for _, path := range files {
		name := filepath.Base(path)
		match := seeyonNumberPattern.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		number, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("%s: parse migration number: %v", name, err)
		}
		counts[number]++
	}
	if len(counts) == 0 {
		t.Fatal("no seeyon_ migrations found")
	}

	for number, count := range counts {
		frozen, known := frozenSeeyonNumberCollisions[number]
		switch {
		case known && count > frozen:
			t.Errorf("seeyon_%03d already has %d migrations; a new migration must take the next unused number", number, frozen)
		case known && count < frozen:
			t.Errorf("seeyon_%03d has %d migrations, fewer than the frozen %d — an applied migration was renamed or removed", number, count, frozen)
		case !known && count > 1:
			t.Errorf("seeyon_%03d is used by %d migrations; take the next unused number instead", number, count)
		}
	}

	for number, frozen := range frozenSeeyonNumberCollisions {
		if counts[number] != frozen {
			t.Errorf("frozen collision seeyon_%03d now has %d migrations, want %d", number, counts[number], frozen)
		}
	}
}
