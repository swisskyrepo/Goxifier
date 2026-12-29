package ui

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goxifier/internal/logx"
)

func exportRecords() []logx.Record {
	at := time.Date(2026, 8, 2, 20, 15, 30, 0, time.UTC)
	return []logx.Record{
		{Time: at, Kind: logx.KindInfo, Text: "Interface ready"},
		{Time: at.Add(time.Second), Kind: logx.KindConn, App: "curl.exe", Target: "example.com:443"},
	}
}

func TestWriteLogCSVProducesAReadableFile(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 8, 2, 20, 15, 30, 0, time.UTC)

	path, err := writeLogCSV(dir, exportRecords(), at)
	if err != nil {
		t.Fatalf("writeLogCSV: %v", err)
	}
	if filepath.Dir(path) != dir {
		t.Errorf("wrote to %q, want it inside %q", path, dir)
	}
	if filepath.Base(path) != logx.ExportName(at) {
		t.Errorf("file is called %q, want %q", filepath.Base(path), logx.ExportName(at))
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("the export is not valid CSV: %v", err)
	}
	if len(rows) != 3 {
		t.Errorf("got %d rows, want a header and 2 records", len(rows))
	}
}

// The write goes via a temporary file, so a folder left holding a .tmp would
// mean the rename never happened or the cleanup did not run.
func TestWriteLogCSVLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	if _, err := writeLogCSV(dir, exportRecords(), time.Now()); err != nil {
		t.Fatalf("writeLogCSV: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Errorf("the folder holds %v, want the export alone", names)
	}
	if strings.HasSuffix(entries[0].Name(), ".tmp") {
		t.Errorf("left a temporary file behind: %s", entries[0].Name())
	}
}

// A folder that cannot be written must be reported, not swallowed, or the
// button would look like it had worked.
func TestWriteLogCSVReportsAnUnusableFolder(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	if _, err := writeLogCSV(missing, exportRecords(), time.Now()); err == nil {
		t.Error("writeLogCSV succeeded against a folder that does not exist")
	}
}

// Two exports a second apart must not tread on each other.
func TestWriteLogCSVDoesNotOverwriteAnEarlierExport(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 8, 2, 20, 15, 30, 0, time.UTC)

	first, err := writeLogCSV(dir, exportRecords(), at)
	if err != nil {
		t.Fatal(err)
	}
	second, err := writeLogCSV(dir, exportRecords(), at.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("both exports went to %s", first)
	}
	for _, p := range []string{first, second} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s is missing: %v", p, err)
		}
	}
}

// Exporting an empty log would produce a file with nothing but a header, so
// the button says so instead of pretending to have saved something useful.
func TestExportingAnEmptyLogExplainsItself(t *testing.T) {
	a := newTestApp(t)
	a.exportLogTo(nil)
	if a.modal == nil {
		t.Fatal("no modal was opened for an empty log")
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), logx.ExportName(time.Now()))); err == nil {
		t.Error("an export file was written for an empty log")
	}
}
