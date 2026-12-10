package capture

import (
	"os"
	"path/filepath"
	"testing"
)

// Within one poll packed-refs is read once per repository, while HEAD is
// resolved on every call: a commit or a branch switch mid-poll is seen at once.
func TestHeadSigReadsPackedRefsOncePerPoll(t *testing.T) {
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
	gitCmd(t, repo, "pack-refs", "--all") // HEAD's branch now lives in packed-refs

	end := pollPackedRefs.begin()
	defer func() { end() }()
	first := sig()
	if _, kept := pollPackedRefs.m[filepath.Join(repo, ".git")]; !kept {
		t.Fatal("packed-refs not kept for the poll")
	}
	commit("b")
	if second := sig(); second == first {
		t.Fatal("a commit mid-poll was not seen")
	}
	gitCmd(t, repo, "switch", "-q", "-c", "other", "HEAD~1")
	if third := sig(); third != first {
		t.Fatalf("a branch switch mid-poll was not seen: %s, want %s", third, first)
	}
	end()
	if pollPackedRefs.m != nil {
		t.Fatal("packed-refs kept after the poll ended")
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

	end := pollPackedRefs.begin()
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
	end = pollPackedRefs.begin()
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
