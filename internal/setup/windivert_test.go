package setup

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledRequiresEveryFile(t *testing.T) {
	dir := t.TempDir()
	if Installed(dir) {
		t.Error("an empty directory reported the driver as installed")
	}

	write := func(name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The loader alone is not enough: without the driver the engine cannot start.
	write("WinDivert.dll")
	if Installed(dir) {
		t.Error("reported installed with only the DLL present")
	}
	if got := Missing(dir); len(got) != 1 || got[0] != "WinDivert64.sys" {
		t.Errorf("Missing = %v, want [WinDivert64.sys]", got)
	}

	write("WinDivert64.sys")
	if !Installed(dir) {
		t.Error("both files are present but Installed reported false")
	}
	if got := Missing(dir); len(got) != 0 {
		t.Errorf("Missing = %v, want empty", got)
	}
}

func TestExtractWritesTheFileAndLeavesNoTemporary(t *testing.T) {
	want := []byte("pretend this is a driver")

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("WinDivert-2.2.2-A/x64/WinDivert.dll")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	dest := filepath.Join(dir, "WinDivert.dll")
	if err := extract(zr.File[0], dest); err != nil {
		t.Fatalf("extract: %v", err)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("the extracted file is missing: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("extracted %q, want %q", got, want)
	}

	// extract writes through a temporary and renames; a leftover would end up
	// shipped next to the executable.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("directory holds %v, want only the extracted file", names)
	}
}

func TestExtractReportsAnUnwritableDestination(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("x")
	w.Write([]byte("data"))
	zw.Close()
	zr, _ := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))

	// A path whose parent directory does not exist cannot be created.
	dest := filepath.Join(t.TempDir(), "no-such-dir", "WinDivert.dll")
	if err := extract(zr.File[0], dest); err == nil {
		t.Error("extract reported success for an unwritable destination")
	}
}

// The checksum is the only thing standing between a download and a kernel
// driver being written to disk, so it must at least be a well-formed digest.
func TestPinnedChecksumIsAValidSHA256(t *testing.T) {
	if len(SHA256) != 64 {
		t.Fatalf("SHA256 is %d characters, want 64", len(SHA256))
	}
	if _, err := hex.DecodeString(SHA256); err != nil {
		t.Errorf("SHA256 is not hexadecimal: %v", err)
	}
	for _, r := range SHA256 {
		if r >= 'A' && r <= 'Z' {
			t.Fatalf("SHA256 contains upper case, but the comparison that uses it is case-insensitive only by accident: %q", SHA256)
		}
	}
}

func TestVersionMatchesTheDownloadURL(t *testing.T) {
	if Version == "" {
		t.Fatal("Version is empty")
	}
	if !bytes.Contains([]byte(URL), []byte(Version)) {
		t.Errorf("URL %q does not mention version %q; the two would drift apart", URL, Version)
	}
}
