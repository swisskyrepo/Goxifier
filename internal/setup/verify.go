package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Verdict is what checking the installed driver files came to.
type Verdict int

const (
	// NotInstalled: one or both files are absent.
	NotInstalled Verdict = iota
	// Verified: every file is byte for byte the one published in the pinned
	// release.
	Verified
	// Mismatch: a file is present but is not the published one. It may be
	// another version, a build from somewhere else, or a file that has been
	// tampered with; from here they are the same answer, which is that this is
	// not the driver Goxifier pinned.
	Mismatch
	// Unreadable: the files are there but could not be read to check.
	Unreadable
)

// Check is the result of examining the driver files in a directory.
type Check struct {
	Verdict Verdict
	// Offending names the files that were missing or did not match, so that
	// the interface can say which rather than only that something is wrong.
	Offending []string
}

// Verified reports the happy case, which is the one the interface shows a
// badge for.
func (c Check) OK() bool { return c.Verdict == Verified }

// Files lists the offending files as a readable phrase.
func (c Check) Files() string { return strings.Join(c.Offending, " and ") }

// Verify hashes the driver files in dir and compares them with the release
// Goxifier pins.
//
// This is a statement about provenance, not about safety: it says the bytes
// are the ones the pinned WinDivert release published, which is what the
// download checked at the time and what nothing has checked since. A file that
// does not match is not necessarily hostile, but it is not what this build was
// tested against and Goxifier has no business claiming otherwise.
func Verify(dir string) Check {
	var missing, bad, unreadable []string
	for _, name := range required {
		path := filepath.Join(dir, name)
		want, pinned := fileSums[name]
		if !pinned {
			continue
		}
		got, err := fileSum(path)
		switch {
		case os.IsNotExist(err):
			missing = append(missing, name)
		case err != nil:
			unreadable = append(unreadable, name)
		case !strings.EqualFold(got, want):
			bad = append(bad, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(bad)
	sort.Strings(unreadable)

	switch {
	case len(missing) > 0:
		return Check{Verdict: NotInstalled, Offending: missing}
	case len(bad) > 0:
		return Check{Verdict: Mismatch, Offending: bad}
	case len(unreadable) > 0:
		return Check{Verdict: Unreadable, Offending: unreadable}
	default:
		return Check{Verdict: Verified}
	}
}

// fileSum is the SHA-256 of a file, streamed rather than read whole: these are
// small, but nothing here needs them in memory.
func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, 64<<20)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
