package capture

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/promptster-ai/promptster-teams-cli/internal/sign"
	"github.com/promptster-ai/promptster-teams-cli/internal/state"
)

// rootStore keeps a rootKey-keyed ledger as one small file per root
// (<state>/<dir>/<rootKey>.json) instead of one file for every root.
//
// It used to be one file: durability.json reached 11 MB on a busy machine, and
// the watch daemon decoded, deep-copied, compared and re-encoded all of it for
// each of its ~380 roots on every 60 s poll, which held ~2 cores constantly.
// Every reader and writer touches exactly one root, so a root's work now reads
// and writes only that root's few KB.
//
// T is the ledger's usual all-roots shape; a per-root file holds the same shape
// with only that root's entries, so the code inside a mutate is unchanged.
type rootStore[T any] struct {
	dir    string // folder under the state dir
	legacy string // the old single file; its lock file still guards the store
	fresh  func() T
	valid  func(T) bool                    // version check; a mismatch reads as empty
	only   func(T, string) T               // the ledger restricted to one root's entries
	roots  func(T) []string                // every root the ledger names in any field
	merge  func(dst *T, src T, key string) // copy root's entries from src into dst
}

// Root keys are gitWatchRootKey hex; anything else is refused rather than used
// in a file name.
var rootFileKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s rootStore[T]) folder() string { return filepath.Join(state.StateDir(), s.dir) }

func (s rootStore[T]) file(key string) string { return filepath.Join(s.folder(), key+".json") }

func (s rootStore[T]) legacyPath() string { return filepath.Join(state.StateDir(), s.legacy) }

// locked runs fn under the store's lock, the same lock file the single-file
// ledger used, so an older binary's writer and this one exclude each other.
func (s rootStore[T]) locked(fn func()) {
	_ = sign.WithBufferLock(s.legacyPath()+".lock", func() error {
		s.foldLegacyUnlocked()
		fn()
		return nil
	})
}

// foldLegacyUnlocked moves the old single file into per-root files and removes
// it. A root that already has its own file keeps it: the legacy file can only
// reappear from an older binary still running (a daemon not yet restarted after
// an upgrade), and the per-root file is the newer state.
func (s rootStore[T]) foldLegacyUnlocked() {
	path := s.legacyPath()
	// #nosec G304 -- fixed file name under the state dir, not user input.
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var led T
	if json.Unmarshal(data, &led) == nil && s.valid(led) {
		for _, key := range s.roots(led) {
			if _, err := os.Stat(s.file(key)); err != nil && !s.writeUnlocked(key, led, nil) {
				return // keep the legacy file until every root is out of it; retried next touch
			}
		}
	}
	_ = os.Remove(path)
}

// readUnlocked returns a root's ledger and the bytes it was read from. A
// missing, unreadable or version-mismatched file reads as empty.
func (s rootStore[T]) readUnlocked(key string) (T, []byte) {
	if !rootFileKey.MatchString(key) {
		return s.fresh(), nil
	}
	// #nosec G304 -- key is checked against rootFileKey above.
	data, err := os.ReadFile(s.file(key))
	if err != nil {
		return s.fresh(), nil
	}
	var led T
	if json.Unmarshal(data, &led) != nil || !s.valid(led) {
		return s.fresh(), data
	}
	return s.only(led, key), data
}

// writeUnlocked saves key's entries of led, skipping the write when the bytes
// are what was read, and removing the file once the root has no entries left.
// It reports whether the root is saved (a key that can't be a file name never
// is). Best-effort for callers, like the single-file ledger: I/O failure never
// blocks them; only the legacy split checks it.
func (s rootStore[T]) writeUnlocked(key string, led T, prev []byte) bool {
	if !rootFileKey.MatchString(key) {
		return true // nothing a file could hold; dropping it loses nothing readable
	}
	own := s.only(led, key)
	if len(s.roots(own)) == 0 {
		if prev != nil {
			_ = os.Remove(s.file(key))
		}
		return true
	}
	data, err := json.Marshal(own)
	if err != nil {
		return false
	}
	if bytes.Equal(data, prev) {
		return true
	}
	if err := os.MkdirAll(s.folder(), 0o700); err != nil {
		return false
	}
	tmp := s.file(key) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return false
	}
	if err := os.Rename(tmp, s.file(key)); err != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}

// peek runs a read-only fn on one root's ledger.
func (s rootStore[T]) peek(key string, fn func(*T)) {
	s.locked(func() {
		led, _ := s.readUnlocked(key)
		fn(&led)
	})
}

// mutate runs load -> fn -> save for one root as ONE locked read-modify-write.
// fn sees and may change only that root's entries.
func (s rootStore[T]) mutate(key string, fn func(*T)) {
	s.locked(func() {
		led, prev := s.readUnlocked(key)
		fn(&led)
		s.writeUnlocked(key, led, prev)
	})
}

// keysUnlocked lists the roots that have a file.
func (s rootStore[T]) keysUnlocked() []string {
	entries, err := os.ReadDir(s.folder())
	if err != nil {
		return nil
	}
	var keys []string
	for _, e := range entries {
		if key, ok := strings.CutSuffix(e.Name(), ".json"); ok && rootFileKey.MatchString(key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// loadAll reads every root into one ledger. Reads every file: for tests and
// tooling, never per root on a poll.
func (s rootStore[T]) loadAll() T {
	out := s.fresh()
	s.locked(func() {
		for _, key := range s.keysUnlocked() {
			led, _ := s.readUnlocked(key)
			s.merge(&out, led, key)
		}
	})
	return out
}

// mutateAll runs fn over every root at once and saves each root it changed.
// Reads every file: for tests and tooling, never per root on a poll.
func (s rootStore[T]) mutateAll(fn func(*T)) {
	s.locked(func() {
		all := s.fresh()
		prev := map[string][]byte{}
		for _, key := range s.keysUnlocked() {
			led, data := s.readUnlocked(key)
			s.merge(&all, led, key)
			prev[key] = data
		}
		fn(&all)
		touched := map[string]bool{}
		for key := range prev {
			touched[key] = true
		}
		for _, key := range s.roots(all) {
			touched[key] = true
		}
		for key := range touched {
			s.writeUnlocked(key, all, prev[key])
		}
	})
}

// rootKeysOf collects the keys of several root-keyed maps.
func rootKeysOf(add func(func(string))) []string {
	seen := map[string]bool{}
	var out []string
	add(func(k string) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	})
	return out
}
