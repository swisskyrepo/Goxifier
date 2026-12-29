package config

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// update rewrites the golden file instead of comparing against it.
var update = flag.Bool("update", false, "rewrite testdata/default.toml from the current defaults")

// The file a first run writes is the first thing a user sees of Goxifier and
// the thing every support answer assumes, so it is pinned here in full rather
// than checked field by field. A deliberate change to the defaults means
// updating testdata/default.toml alongside; an accidental one shows up as a
// diff in a review.
//
// Run with -update to rewrite the golden file from the current defaults.
func TestDefaultConfigMatchesTheGoldenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	c := Default()
	c.SetPath(path)
	if err := c.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	golden := filepath.Join("testdata", "default.toml")
	if *update {
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s", golden)
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("the written defaults differ from %s:\n%s", golden, firstDiff(string(want), string(got)))
	}
}

// The golden file has to be a document the loader accepts and reproduces, or
// it would only be pinning how the defaults are written and not that they can
// be read back.
func TestGoldenFileRoundTrips(t *testing.T) {
	golden := filepath.Join("testdata", "default.toml")
	data, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("the golden file does not load: %v", err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Errorf("loading and saving the golden file changed it:\n%s", firstDiff(string(data), string(again)))
	}
}

// firstDiff reports the first line that differs, which is far easier to read
// than two copies of a hundred-line file.
func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return "line " + itoa(i+1) + "\n  want: " + wl + "\n  got:  " + gl
		}
	}
	return "(the files differ only in trailing bytes)"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
