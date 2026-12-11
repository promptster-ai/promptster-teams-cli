//go:build darwin

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/promptster-ai/promptster-teams-cli/internal/state"
)

type darwinManager struct{}

// New returns the launchd-backed autostart manager for macOS.
func New() Manager { return darwinManager{} }

// logPath is where the launchd job tees the watcher's stdout/stderr (macOS
// only; systemd logs to journald and Task Scheduler inherits). It sits alongside
// the manual daemon's log under ~/.promptster-teams.
func logPath() string { return filepath.Join(state.GlobalPromptsterDir(), "daemon.log") }

// plistPath is ~/Library/LaunchAgents/ai.promptster.teams.plist.
func plistPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), nil
}

// guiTarget is the launchd domain/service specifier for the current user's GUI
// session, e.g. gui/501 or gui/501/ai.promptster.teams.
func guiTarget(withLabel bool) string {
	t := fmt.Sprintf("gui/%d", os.Getuid())
	if withLabel {
		t += "/" + label
	}
	return t
}

// launchctl runs one launchctl command; a variable so tests can stand in.
var launchctl = func(args ...string) ([]byte, error) {
	// #nosec G204 -- callers pass constant subcommands and uid/label-derived
	// targets, or plistPath() under the user's home; never user input.
	return exec.Command("launchctl", args...).CombinedOutput()
}

var sleep = time.Sleep

// bootstrapWhenGone loads plist once the job's previous registration is gone.
//
// `launchctl bootout` returns before launchd has finished tearing the job down
// (it still has to stop the running watcher), and a bootstrap in that window
// fails with error 5, "Input/output error". That is what every upgrade hit:
// the package's postinstall re-points autostart (bootout, then bootstrap at
// once), the bootstrap failed, and the old daemon kept running until the
// engineer ran `autostart enable` by hand or logged in again. So wait for the
// job to leave the domain, and retry the bootstrap a few times besides, since
// "gone from print" can still race the teardown. If it never loads, the error
// stands and the caller tells the engineer to run `autostart enable`.
func bootstrapWhenGone(plist string) error {
	for i := 0; i < 50; i++ { // up to ~10 s for a watcher to exit
		if _, err := launchctl("print", guiTarget(true)); err != nil {
			break // not loaded
		}
		sleep(200 * time.Millisecond)
	}
	var out []byte
	var err error
	for attempt := 1; attempt <= 5; attempt++ {
		// Only bootstrap's own success counts. A job that `print` still finds may
		// be the old registration, which points at the same binary path, so it
		// can't be told from the new one; reporting that as success would hide a
		// failed repair and its "run autostart enable" hint.
		if out, err = launchctl("bootstrap", guiTarget(false), plist); err == nil {
			return nil
		}
		sleep(time.Duration(attempt) * 500 * time.Millisecond)
	}
	return fmt.Errorf("launchctl bootstrap failed: %v: %s", err, out)
}

func (darwinManager) Enable() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	p, err := plistPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(p, []byte(renderPlist(state.SelfBin(), logPath(), home)), 0o600); err != nil {
		return err
	}
	// Clear any stale registration first (ignore errors — it may not be loaded),
	// then load the fresh plist and kick it running now.
	_, _ = launchctl("bootout", guiTarget(true))
	if err := bootstrapWhenGone(p); err != nil {
		return err
	}
	// #nosec G204 -- constant subcommands; target is uid/label-derived.
	_ = exec.Command("launchctl", "kickstart", "-k", guiTarget(true)).Run()
	return nil
}

// Stop boots the job out of the current GUI domain, which disarms KeepAlive and
// terminates the watcher, but leaves the plist on disk. launchd re-bootstraps
// everything in ~/Library/LaunchAgents at the next login, so autostart survives
// — this only ends the current session's capture.
func (darwinManager) Stop() error {
	if st, _ := (darwinManager{}).Status(); !st.Installed {
		return nil
	}
	// #nosec G204 -- constant subcommands; target is gui/<uid>/<label>, not user input.
	if out, err := exec.Command("launchctl", "bootout", guiTarget(true)).CombinedOutput(); err != nil {
		// bootout exits non-zero when the job isn't loaded — that's the desired
		// end state, not a failure. Only a still-loaded job is worth reporting.
		if err := exec.Command("launchctl", "print", guiTarget(true)).Run(); err == nil {
			return fmt.Errorf("launchctl bootout failed: %s", out)
		}
	}
	return nil
}

func (darwinManager) Disable() error {
	p, err := plistPath()
	if err != nil {
		return err
	}
	// #nosec G204 -- constant subcommands; target is uid/label-derived.
	_ = exec.Command("launchctl", "bootout", guiTarget(true)).Run()
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (darwinManager) Status() (State, error) {
	p, err := plistPath()
	if err != nil {
		return State{}, err
	}
	// #nosec G304 -- p is plistPath() under the user's home, not user input.
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return State{Detail: "not enabled"}, nil
		}
		return State{}, err
	}
	st := State{Installed: true, ProgramPath: programPathFromPlist(string(data))}
	// #nosec G204 -- constant subcommands; target is uid/label-derived.
	if err := exec.Command("launchctl", "print", guiTarget(true)).Run(); err != nil {
		st.Detail = "installed but not loaded (try re-running enable)"
		return st, nil
	}
	st.Loaded = true
	st.Detail = "enabled (launchd, runs at login)"
	return st, nil
}
