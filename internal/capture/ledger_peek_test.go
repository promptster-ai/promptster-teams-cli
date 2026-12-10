package capture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The poll's read-only checks read the cached ledger in place. They must still
// see another process's write, and must never change the cached copy.
func TestPeekSeesExternalReplaceAndLeavesCacheAlone(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	mutateReworkLedger(func(led *reworkLedger) { led.Branches = map[string]string{"r": "feat/a"} })
	if b, _ := reworkLedgerBranchState("r"); b != "feat/a" {
		t.Fatalf("branch %q, want feat/a", b)
	}

	other := reworkLedger{V: reworkLedgerVersion, Roots: map[string]map[string][]durTrackedRange{}, Branches: map[string]string{"r": "feat/b"}}
	data, _ := json.Marshal(other)
	tmp := filepath.Join(filepath.Dir(reworkLedgerPath()), "other.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, reworkLedgerPath()); err != nil {
		t.Fatal(err)
	}
	if b, _ := reworkLedgerBranchState("r"); b != "feat/b" {
		t.Fatalf("stale peek after external replace: %q", b)
	}
	if !reworkLedgerHasRoot("r") || reworkLedgerHasRoot("other") {
		t.Fatal("reworkLedgerHasRoot wrong after external replace")
	}
	if b := loadReworkLedger().Branches["r"]; b != "feat/b" {
		t.Fatalf("cache changed by a peek: %q", b)
	}
}

// harvestDurable skips its write when nothing matured and no tombstone is stale,
// and still harvests and prunes when there is something to do.
func TestHarvestSkipsOnlyWhenNothingToDo(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	root := t.TempDir()
	key := gitWatchRootKey(root)
	now := time.Now().UnixMilli()
	young := durTrackedRange{Start: 1, End: 2, LineageID: "young", BornTsMs: now}
	mutateDurabilityLedger(func(led *durabilityLedger) {
		led.Roots[key] = map[string][]durTrackedRange{"a.go": {young}}
	})
	before, err := os.Stat(durabilityLedgerPath())
	if err != nil {
		t.Fatal(err)
	}
	if got := harvestDurable(Session{TaskRoot: root}, root, key, now); len(got) != 0 {
		t.Fatalf("harvested %d verdicts from a young range", len(got))
	}
	if after, _ := os.Stat(durabilityLedgerPath()); !os.SameFile(before, after) {
		t.Fatal("a harvest with nothing to do rewrote the ledger")
	}

	// A stale tombstone (no ai-paths entry backs it) is pruned.
	mutateDurabilityLedger(func(led *durabilityLedger) {
		led.Seeded = map[string]map[string]int64{key: {"gone.go": 1}}
	})
	harvestDurable(Session{TaskRoot: root}, root, key, now)
	if _, ok := loadDurabilityLedger().Seeded[key]; ok {
		t.Fatal("stale seed tombstone survived the harvest")
	}

	// A matured range is harvested; the young one stays.
	old := durTrackedRange{Start: 5, End: 6, LineageID: "old", BornTsMs: now - durabilityWindowMs}
	mutateDurabilityLedger(func(led *durabilityLedger) {
		led.Roots[key]["b.go"] = []durTrackedRange{old}
	})
	harvestDurable(Session{TaskRoot: root}, root, key, now)
	files := loadDurabilityLedger().Roots[key]
	if _, ok := files["b.go"]; ok {
		t.Fatal("matured range was not harvested")
	}
	if len(files["a.go"]) != 1 {
		t.Fatalf("young range lost: %+v", files)
	}
}
