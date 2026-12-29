package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"goxifier/internal/config"
	"goxifier/internal/logx"
)

// exportLogTo writes the log out as CSV for troubleshooting: something to
// attach to a bug report, or to sort and filter in a spreadsheet.
//
// The file lands in the configuration folder, which is beside the executable,
// rather than behind a save dialog. It is a diagnostic dump, and a known place
// with a stamped name is quicker than being asked where to put it. Explorer is
// opened on the result so it is ready to pick up.
func (a *App) exportLogTo(records []logx.Record) {
	if len(records) == 0 {
		a.openModal(newNoticeModal("Nothing to export",
			"The log is empty. Start proxifying and try again once there are events to look at."))
		return
	}
	dir, err := config.Dir()
	if err != nil {
		a.lg.Errorf("could not locate the configuration folder: %v", err)
		a.openModal(newNoticeModal("Could not export the log", err.Error()))
		return
	}
	path, err := writeLogCSV(dir, records, time.Now())
	if err != nil {
		a.lg.Errorf("could not export the log: %v", err)
		a.openModal(newNoticeModal("Could not export the log", err.Error()))
		return
	}
	a.lg.Infof("exported %d log records to %s", len(records), path)
	_ = exec.Command("explorer.exe", "/select,", path).Start()
}

// writeLogCSV writes the records into dir and returns the path.
//
// It writes to a temporary file and renames, so a failure part way through
// leaves no half-written export to be mistaken for a complete one.
func writeLogCSV(dir string, records []logx.Record, at time.Time) (string, error) {
	path := filepath.Join(dir, logx.ExportName(at))

	f, err := os.CreateTemp(dir, "goxifier-log-*.csv.tmp")
	if err != nil {
		return "", fmt.Errorf("create the export file: %w", err)
	}
	tmp := f.Name()
	defer func() {
		// Harmless once the rename has succeeded; the name is gone by then.
		_ = os.Remove(tmp)
	}()

	if err := logx.WriteCSV(f, records); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("write the export: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("write the export: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", fmt.Errorf("save the export as %s: %w", path, err)
	}
	return path, nil
}
