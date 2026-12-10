package capture

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/promptster-ai/promptster-teams-cli/internal/state"
)

func writeLegacy(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(state.StateDir(), name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// The single-file ledgers are split into one file per root on first touch, with
// every field of every root kept, and the old file removed.
func TestLegacyLedgersSplitPerRoot(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	writeLegacy(t, "durability.json", `{"v":1,
		"roots":{"a":{"x.go":[{"start":1,"end":3,"lineageId":"L","bornTsMs":5}]},"b":{}},
		"cursors":{"a":"sha-a","c":"sha-c"},"inventoried":{"a":7},"seeded":{"b":{"y.go":9}}}`)
	writeLegacy(t, "rework.json", `{"v":1,"roots":{"a":{}},"seeded":{"d":{"z.go":1}},
		"branches":{"a":"feat/a"},"adopting":{"a":true}}`)

	if c, _ := durabilityCursor("c"); c != "sha-c" {
		t.Fatalf("cursor c = %q after split", c)
	}
	if !reworkLedgerHasRoot("a") || !reworkLedgerHasRoot("d") {
		t.Fatal("rework roots lost in the split")
	}
	for _, name := range []string{"durability.json", "rework.json"} {
		if _, err := os.Stat(filepath.Join(state.StateDir(), name)); !os.IsNotExist(err) {
			t.Fatalf("%s left behind after the split", name)
		}
	}
	for _, key := range []string{"a", "b", "c"} {
		mustStat(t, durabilityStore.file(key))
	}

	led := loadDurabilityLedger()
	if got := led.Roots["a"]["x.go"]; len(got) != 1 || got[0].BornTsMs != 5 {
		t.Fatalf("root a's spans: %+v", got)
	}
	if _, ok := led.Roots["b"]; !ok || led.Seeded["b"]["y.go"] != 9 || led.Inventoried["a"] != 7 {
		t.Fatalf("fields lost in the split: %+v", led)
	}
	rw := loadReworkLedger()
	if rw.Branches["a"] != "feat/a" || !rw.Adopting["a"] || rw.Seeded["d"]["z.go"] != 1 {
		t.Fatalf("rework fields lost in the split: %+v", rw)
	}
}

// A legacy file written again by an older binary still running adds the roots
// it alone has, and never overwrites a root's own newer file.
func TestLegacyLedgerReappearingKeepsNewerRoots(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	advanceDurabilityCursor("a", "new")
	writeLegacy(t, "durability.json", `{"v":1,"roots":{},"cursors":{"a":"old","e":"sha-e"}}`)
	if c, _ := durabilityCursor("a"); c != "new" {
		t.Fatalf("root a = %q: the legacy file overwrote a newer root", c)
	}
	if c, _ := durabilityCursor("e"); c != "sha-e" {
		t.Fatalf("root e = %q: a root only the legacy file has was dropped", c)
	}
}

// A reappearing old file is folded per root: a root whose own file doesn't
// decode is rebuilt from the old copy. A root that can't be copied keeps the
// old file, its only state, and the store waits until it can.
func TestLegacyLedgerReappearingRepairsAndSkipsPerRoot(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	advanceDurabilityCursor("z", "1") // the store's folder now exists
	if err := os.WriteFile(durabilityStore.file("a"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocker := durabilityStore.file("b") + ".tmp" // b's copy can't be written
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLegacy(t, "durability.json", `{"v":1,"roots":{},"cursors":{"a":"old-a","b":"old-b","c":"old-c"}}`)

	if durabilityStore.usable() {
		t.Fatal("store usable while a root's only copy could not be written")
	}
	mustStat(t, durabilityStore.legacyPath())
	// The failed fold took back what it copied: an older daemon's later write
	// to the old file must still win on the retry.
	writeLegacy(t, "durability.json", `{"v":1,"roots":{},"cursors":{"a":"newer-a","b":"old-b","c":"old-c"}}`)
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if !durabilityStore.usable() {
		t.Fatal("store still unusable once the root could be copied")
	}
	for key, want := range map[string]string{"a": "newer-a", "b": "old-b", "c": "old-c", "z": "1"} {
		if c, ok := durabilityCursor(key); !ok || c != want {
			t.Fatalf("root %s = %q (ok=%v), want %q", key, c, ok, want)
		}
	}
	if _, err := os.Stat(durabilityStore.legacyPath()); !os.IsNotExist(err) {
		t.Fatal("old file left after folding")
	}
}

// A root's update touches only that root's file, a no-op skips the write, and a
// root with nothing left loses its file.
func TestPerRootWritesStayInTheirRoot(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	advanceDurabilityCursor("a", "1")
	advanceDurabilityCursor("b", "1")
	a0, b0 := mustStat(t, durabilityStore.file("a")), mustStat(t, durabilityStore.file("b"))

	advanceDurabilityCursor("a", "1") // same value
	if !os.SameFile(a0, mustStat(t, durabilityStore.file("a"))) {
		t.Fatal("a no-op update rewrote the root's file")
	}
	advanceDurabilityCursor("a", "2")
	if os.SameFile(a0, mustStat(t, durabilityStore.file("a"))) {
		t.Fatal("a real update did not write the root's file")
	}
	if !os.SameFile(b0, mustStat(t, durabilityStore.file("b"))) {
		t.Fatal("an update to root a rewrote root b's file")
	}

	mutateDurabilityRoot("a", func(led *durabilityLedger) { delete(led.Cursors, "a") })
	if _, err := os.Stat(durabilityStore.file("a")); !os.IsNotExist(err) {
		t.Fatal("an emptied root kept its file")
	}

	// A root present with no spans still counts (reworkLedgerHasRoot reads presence).
	mutateReworkRoot("r", func(led *reworkLedger) { led.Roots["r"] = map[string][]durTrackedRange{} })
	if !reworkLedgerHasRoot("r") {
		t.Fatal("a present-but-empty rework root was dropped")
	}
}

// mutateAll, used by tests and tooling, saves every root it changed and drops
// the ones it removed; a key that can't be a file name is never written.
func TestMutateAllRoundTrips(t *testing.T) {
	t.Setenv("PROMPTSTER_STATE_DIR", t.TempDir())
	mutateDurabilityLedger(func(led *durabilityLedger) {
		led.Cursors = map[string]string{"a": "1", "b": "2", "../escape": "x"}
	})
	mutateDurabilityLedger(func(led *durabilityLedger) { delete(led.Cursors, "b") })
	got := loadDurabilityLedger().Cursors
	if !reflect.DeepEqual(got, map[string]string{"a": "1"}) {
		t.Fatalf("cursors after mutateAll: %v", got)
	}
	if _, err := os.Stat(filepath.Join(state.StateDir(), "escape.json")); !os.IsNotExist(err) {
		t.Fatal("a path-like root key was written outside the store")
	}
}

// A split that can't write a root keeps the legacy file, so nothing is lost and
// the next touch retries.
func TestLegacySplitKeepsFileWhenAWriteFails(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROMPTSTER_STATE_DIR", dir)
	writeLegacy(t, "durability.json", `{"v":1,"roots":{},"cursors":{"a":"sha-a"}}`)
	// A plain file where the store's folder should be makes every root write fail.
	if err := os.WriteFile(filepath.Join(dir, "durability"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// Until the split succeeds the store neither reads nor writes: no root reads
	// as empty-and-baselined, and nothing is written over the old file's state.
	if c, ok := durabilityCursor("a"); ok || c != "" {
		t.Fatalf("store read %q (ok=%v) while the split was blocked", c, ok)
	}
	if durabilityStore.usable() {
		t.Fatal("store reported usable while the split was blocked")
	}
	advanceDurabilityCursor("a", "would-overwrite")
	mustStat(t, filepath.Join(dir, "durability.json"))

	if err := os.Remove(filepath.Join(dir, "durability")); err != nil {
		t.Fatal(err)
	}
	if c, _ := durabilityCursor("a"); c != "sha-a" {
		t.Fatalf("cursor after the retried split = %q", c)
	}
	if _, err := os.Stat(filepath.Join(dir, "durability.json")); !os.IsNotExist(err) {
		t.Fatal("legacy file left after a successful split")
	}
}

// An old file that doesn't decode is kept aside, not deleted, and the store
// starts empty, as the single file's reader treated it.
func TestUnreadableLegacyLedgerIsKeptAside(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROMPTSTER_STATE_DIR", dir)
	writeLegacy(t, "rework.json", `{"v":1,"roots":`)
	if reworkLedgerHasRoot("a") {
		t.Fatal("an unreadable old file produced a root")
	}
	mustStat(t, filepath.Join(dir, "rework.json.unreadable"))
	mutateReworkRoot("a", func(led *reworkLedger) { led.Branches = map[string]string{"a": "feat"} })
	if b, _ := reworkLedgerBranchState("a"); b != "feat" {
		t.Fatalf("store unusable after setting the unreadable file aside: %q", b)
	}
}

// A fold whose last step, removing the old file, fails takes back its copies
// too, the first split's whole folder included.
func TestLegacyFoldUndoneWhenOldFileStays(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory its owner can't write to")
	}
	dir := t.TempDir()
	t.Setenv("PROMPTSTER_STATE_DIR", dir)
	writeLegacy(t, "durability.json", `{"v":1,"roots":{},"cursors":{"a":"old-a"}}`)
	// The lock file and the store folder must already exist for a fold to
	// write at all once the state dir is read-only.
	if err := os.WriteFile(durabilityStore.legacyPath()+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(durabilityStore.folder(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if durabilityStore.usable() {
		t.Fatal("store usable while the old file could not be removed")
	}
	if _, err := os.Stat(durabilityStore.file("a")); !os.IsNotExist(err) {
		t.Fatal("a failed fold left its copy behind")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeLegacy(t, "durability.json", `{"v":1,"roots":{},"cursors":{"a":"newer-a"}}`)
	if c, ok := durabilityCursor("a"); !ok || c != "newer-a" {
		t.Fatalf("root a = %q (ok=%v) after the retried fold, want newer-a", c, ok)
	}
}
