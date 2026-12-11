//go:build darwin

package service

import (
	"errors"
	"testing"
	"time"
)

// fakeLaunchd stands in for launchctl: the job stays loaded for `lingering`
// prints after bootout, and bootstrap fails with error 5 `failing` times.
type fakeLaunchd struct {
	lingering, failing int
	bootstraps         int
	loaded             bool
}

func (f *fakeLaunchd) run(args ...string) ([]byte, error) {
	switch args[0] {
	case "print":
		if f.lingering > 0 {
			f.lingering--
			return nil, nil
		}
		if f.loaded {
			return nil, nil
		}
		return nil, errors.New("exit status 113")
	case "bootstrap":
		f.bootstraps++
		if f.failing > 0 {
			f.failing--
			return []byte("Bootstrap failed: 5: Input/output error"), errors.New("exit status 5")
		}
		f.loaded = true
		return nil, nil
	}
	return nil, nil
}

func useFake(t *testing.T, f *fakeLaunchd) {
	t.Helper()
	oldRun, oldSleep := launchctl, sleep
	launchctl, sleep = f.run, func(time.Duration) {}
	t.Cleanup(func() { launchctl, sleep = oldRun, oldSleep })
}

// The upgrade path's bootout returns while the old watcher is still being torn
// down; the bootstrap waits for it, and retries the I/O error it would hit.
func TestBootstrapWaitsForTeardownAndRetries(t *testing.T) {
	f := &fakeLaunchd{lingering: 3, failing: 2}
	useFake(t, f)
	if err := bootstrapWhenGone("/x.plist"); err != nil {
		t.Fatalf("bootstrap = %v, want success after the teardown", err)
	}
	if f.bootstraps != 3 || !f.loaded {
		t.Fatalf("bootstraps = %d loaded = %v, want 3 and loaded", f.bootstraps, f.loaded)
	}
}

// A job that never leaves (bootout failed, or a teardown past the wait) is the
// old registration: bootstrap's failure is reported, never taken as success.
func TestBootstrapFailsWhileOldJobStaysLoaded(t *testing.T) {
	f := &fakeLaunchd{loaded: true, failing: 100}
	useFake(t, f)
	if err := bootstrapWhenGone("/x.plist"); err == nil {
		t.Fatal("an old registration that never left was reported as a successful load")
	}
}

// A bootstrap that never succeeds still reports the failure, so the caller can
// tell the engineer to run `autostart enable`.
func TestBootstrapGivesUp(t *testing.T) {
	f := &fakeLaunchd{failing: 100}
	useFake(t, f)
	if err := bootstrapWhenGone("/x.plist"); err == nil {
		t.Fatal("bootstrap that always fails reported success")
	}
	if f.bootstraps != 5 {
		t.Fatalf("bootstraps = %d, want 5 tries", f.bootstraps)
	}
}
