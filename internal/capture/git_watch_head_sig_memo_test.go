package capture

import (
	"os"
	"path/filepath"
	"testing"
)

// Within one poll a checkout's HEAD is read once; outside a poll, and in the
// next one, a moved HEAD is seen at once.
func TestHeadSigIsReadOncePerPoll(t *testing.T) {
	isolateCaptureRoots(t)
	repo := t.TempDir()
	gitInitWithRemote(t, repo)
	commit := func(name string) {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		gitCmd(t, repo, "add", name)
		gitCmd(t, repo, "commit", "-q", "-m", name)
	}
	sig := func() string {
		s, ok := checkoutHeadSig(repo)
		if !ok {
			t.Fatal("checkoutHeadSig not ok")
		}
		return s
	}

	commit("a")
	first := sig()
	commit("b")
	second := sig()
	if second == first {
		t.Fatal("outside a poll, a moved HEAD was not seen")
	}

	end := pollHeadSigs.begin()
	inPoll := sig()
	commit("c")
	if again := sig(); again != inPoll {
		t.Fatalf("within one poll HEAD was read twice: %s then %s", inPoll, again)
	}
	end()

	if after := sig(); after == inPoll {
		t.Fatal("after the poll ended, the remembered HEAD was still served")
	}
	end = pollHeadSigs.begin()
	defer end()
	if next := sig(); next == inPoll {
		t.Fatal("the next poll served the last poll's HEAD")
	}
}

// A replace ref that appears mid-poll is seen on the next lookup in that poll,
// loose or packed, so no ancestry answer is computed under it and kept by HEAD.
func TestHeadSigMemoRechecksReplaceRefs(t *testing.T) {
	isolateCaptureRoots(t)
	repo := t.TempDir()
	gitInitWithRemote(t, repo)
	if err := os.WriteFile(filepath.Join(repo, "a"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, repo, "add", "a")
	gitCmd(t, repo, "commit", "-q", "-m", "a")
	gitCmd(t, repo, "commit", "-q", "--allow-empty", "-m", "b")

	end := pollHeadSigs.begin()
	defer func() { end() }()
	if _, ok := checkoutHeadSig(repo); !ok {
		t.Fatal("plain repo not memoizable")
	}
	gitCmd(t, repo, "replace", "HEAD", "HEAD~1")
	if _, ok := checkoutHeadSig(repo); ok {
		t.Fatal("a loose replace ref added mid-poll was not seen")
	}
	end()

	// The same through packed-refs, in a fresh poll that first memoized it clean.
	gitCmd(t, repo, "replace", "-d", "HEAD")
	end = pollHeadSigs.begin()
	if _, ok := checkoutHeadSig(repo); !ok {
		t.Fatal("repo not memoizable once the replace ref was gone")
	}
	gitCmd(t, repo, "replace", "HEAD", "HEAD~1")
	gitCmd(t, repo, "pack-refs", "--all")
	if entries, _ := os.ReadDir(filepath.Join(repo, ".git", "refs", "replace")); len(entries) != 0 {
		t.Fatal("pack-refs left the replace ref loose")
	}
	if _, ok := checkoutHeadSig(repo); ok {
		t.Fatal("a packed replace ref was not seen")
	}
}
