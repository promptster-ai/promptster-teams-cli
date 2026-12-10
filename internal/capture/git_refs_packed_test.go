package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// packedRef reads every line shape packed-refs has: the header, peeled tag
// lines, CRLF endings, a last line with no newline, and a short sha.
func TestPackedRefLineShapes(t *testing.T) {
	a := strings.Repeat("a", 40)
	b := strings.Repeat("b", 40)
	c := strings.Repeat("c", 40)
	body := "# pack-refs with: peeled fully-peeled sorted \n" +
		a + " refs/heads/main\n" +
		b + " refs/tags/v1\n" +
		"^" + c + "\n" +
		b + " refs/heads/crlf\r\n" +
		"abc123 refs/heads/short\n" +
		c + " refs/heads/last"
	common := t.TempDir()
	if err := os.WriteFile(filepath.Join(common, "packed-refs"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := fileRefs{gitdir: common, common: common}

	for _, tc := range []struct {
		name, sha string
		found, ok bool
	}{
		{"refs/heads/main", a, true, true},
		{"refs/heads/crlf", b, true, true},
		{"refs/heads/last", c, true, true},
		{"refs/heads/short", "abc123", false, false},
		{"refs/heads/missing", "", false, true},
		{"refs/heads/mai", "", false, true}, // a prefix of a real name is not it
	} {
		sha, found, ok := r.packedRef(tc.name)
		if sha != tc.sha || found != tc.found || ok != tc.ok {
			t.Errorf("packedRef(%q) = %q,%v,%v; want %q,%v,%v", tc.name, sha, found, ok, tc.sha, tc.found, tc.ok)
		}
	}

	// No packed-refs file at all is an empty set, not a failure.
	empty := fileRefs{gitdir: t.TempDir(), common: t.TempDir()}
	if sha, found, ok := empty.packedRef("refs/heads/main"); sha != "" || found || !ok {
		t.Errorf("missing packed-refs = %q,%v,%v; want \"\",false,true", sha, found, ok)
	}
}
