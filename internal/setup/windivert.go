// Package setup fetches the WinDivert driver that the engine depends on.
//
// WinDivert is distributed by its author under the LGPL v3 / GPL v2 and is not
// bundled with Goxifier, so it is downloaded from the official release on
// first use and verified against a pinned checksum.
package setup

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The pinned WinDivert release. Update the checksums together with the URL.
const (
	Version = "2.2.2"
	URL     = "https://github.com/basil00/WinDivert/releases/download/v2.2.2/WinDivert-2.2.2-A.zip"
	SHA256  = "63cb41763bb4b20f600b6de04e991a9c2be73279e317d4d82f237b150c5f3f15"
)

// fileSums are the SHA-256 of the x64 members of that archive.
//
// The archive checksum only says something at the moment of the download. It
// cannot say anything about the files sitting next to the executable now:
// those may have been copied in by hand, left over from another version, or
// replaced. Pinning the members lets that question be asked at any time, and a
// driver is worth asking about, since loading one hands it the kernel.
var fileSums = map[string]string{
	"WinDivert.dll":   "c1e060ee19444a259b2162f8af0f3fe8c4428a1c6f694dce20de194ac8d7d9a2",
	"WinDivert64.sys": "8da085332782708d8767bcace5327a6ec7283c17cfb85e40b03cd2323a90ddc2",
}

// Files that must end up next to the executable.
var required = []string{"WinDivert.dll", "WinDivert64.sys"}

// Installed reports whether the driver files are already present in dir.
func Installed(dir string) bool {
	for _, name := range required {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}

// Missing lists the required files that are absent from dir.
func Missing(dir string) []string {
	var out []string
	for _, name := range required {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			out = append(out, name)
		}
	}
	return out
}

// Install downloads the pinned WinDivert release and extracts the driver files
// into dir. progress, if non-nil, receives human-readable status lines.
func Install(dir string, progress func(string)) error {
	report := func(format string, a ...any) {
		if progress != nil {
			progress(fmt.Sprintf(format, a...))
		}
	}
	if runtime.GOARCH != "amd64" {
		return fmt.Errorf("this build supports 64-bit Windows only (running on %s)", runtime.GOARCH)
	}

	report("Downloading WinDivert %s...", Version)
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Get(URL)
	if err != nil {
		return fmt.Errorf("download WinDivert: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download WinDivert: server returned %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return fmt.Errorf("download WinDivert: %w", err)
	}

	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, SHA256) {
		return fmt.Errorf(
			"refusing to install a driver that could not be verified: the downloaded archive has checksum %s, expected %s",
			got, SHA256)
	}
	report("Checksum verified. Extracting...")

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("open WinDivert archive: %w", err)
	}

	wanted := map[string]bool{}
	for _, name := range required {
		wanted[strings.ToLower(name)] = true
	}
	found := map[string]bool{}

	for _, f := range zr.File {
		base := strings.ToLower(path.Base(f.Name))
		if !wanted[base] || found[base] {
			continue
		}
		// The archive ships 32-bit and 64-bit builds side by side.
		if !strings.Contains(strings.ToLower(f.Name), "x64/") {
			continue
		}
		if err := extract(f, filepath.Join(dir, path.Base(f.Name))); err != nil {
			return err
		}
		found[base] = true
		report("Installed %s", path.Base(f.Name))
	}

	var missing []string
	for _, name := range required {
		if !found[strings.ToLower(name)] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("the archive did not contain %s", strings.Join(missing, " and "))
	}
	return nil
}

func extract(f *zip.File, dest string) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("read %s from archive: %w", f.Name, err)
	}
	defer rc.Close()

	tmp := dest + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("write %s: %w", dest, err)
	}
	if _, err := io.Copy(out, io.LimitReader(rc, 16<<20)); err != nil {
		out.Close()
		os.Remove(tmp)
		return fmt.Errorf("write %s: %w", dest, err)
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("install %s: %w", dest, err)
	}
	return nil
}
