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
