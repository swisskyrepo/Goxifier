package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// The pinned member checksums have to be the ones the pinned archive actually
// contains, and there has to be one for every file the installer puts down.
// A file with no checksum would be installed and then reported as verified
// without anything having been checked.
func TestEveryRequiredFileIsPinned(t *testing.T) {
	for _, name := range required {
		sum, ok := fileSums[name]
		if !ok {
			t.Errorf("%s is installed but has no pinned checksum", name)
			continue
		}
		if len(sum) != 64 {
			t.Errorf("%s has checksum %q, which is not a SHA-256", name, sum)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			t.Errorf("%s has checksum %q, which is not hex: %v", name, sum, err)
		}
	}
	for name := range fileSums {
		var found bool
		for _, r := range required {
			if r == name {
				found = true
			}
		}
		if !found {
			t.Errorf("%s has a pinned checksum but is never installed", name)
		}
	}
}

// write puts a file of known content in dir and returns its checksum.
func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// pin points the checksums at the files this test just wrote, so the cases
// below exercise Verify rather than the real driver.
func pin(t *testing.T, sums map[string]string) {
	t.Helper()
	restore := fileSums
	fileSums = sums
	t.Cleanup(func() { fileSums = restore })
}

func TestVerifyRecognisesThePublishedFiles(t *testing.T) {
	dir := t.TempDir()
	sums := map[string]string{}
	for _, name := range required {
		sums[name] = write(t, dir, name, "the published "+name)
	}
	pin(t, sums)

	got := Verify(dir)
	if !got.OK() {
		t.Errorf("verdict = %v on files that match, offending %v", got.Verdict, got.Offending)
	}
}

// The case the badge exists for: a driver that is present but is not the one
// the pinned release published.
func TestVerifyCatchesAFileThatDoesNotMatch(t *testing.T) {
	dir := t.TempDir()
	sums := map[string]string{}
	for _, name := range required {
		sums[name] = write(t, dir, name, "the published "+name)
	}
	pin(t, sums)

	// Someone drops another build in its place.
	if err := os.WriteFile(filepath.Join(dir, required[0]), []byte("something else"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Verify(dir)
	if got.Verdict != Mismatch {
		t.Fatalf("verdict = %v, want Mismatch", got.Verdict)
	}
	if got.OK() {
		t.Error("a file that does not match was reported as verified")
	}
	if got.Files() != required[0] {
		t.Errorf("offending = %q, want %q", got.Files(), required[0])
	}
}

// Missing files are not a mismatch: there is nothing to have tampered with,
// and the box has a different thing to say about it.
func TestVerifySeparatesMissingFromWrong(t *testing.T) {
	dir := t.TempDir()
	sums := map[string]string{}
	for _, name := range required {
		sums[name] = "0000000000000000000000000000000000000000000000000000000000000000"
	}
	pin(t, sums)

	if got := Verify(dir); got.Verdict != NotInstalled {
		t.Errorf("verdict = %v on an empty directory, want NotInstalled", got.Verdict)
	}

	// One present but wrong, one still absent: the absent one is the more
	// pressing answer, since the engine cannot start at all without it.
	write(t, dir, required[0], "not the published file")
	if got := Verify(dir); got.Verdict != NotInstalled {
		t.Errorf("verdict = %v with a file still missing, want NotInstalled", got.Verdict)
	}
}
