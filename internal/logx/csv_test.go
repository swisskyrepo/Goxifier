package logx

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"
)

func exportFixture() []Record {
	base := time.Date(2026, 8, 2, 20, 15, 30, 400_000_000, time.UTC)
	return []Record{
		{Time: base, Kind: KindInfo, Text: "Interface ready"},
		{
			Time: base.Add(time.Second), Kind: KindConn,
			App: "curl.exe", PID: 4321, Target: "example.com:443",
			Rule: "Command shells", Action: "Proxy", Proxy: "Burp Suite (https 10.10.10.10:8080)",
			Text: "tunnelled",
		},
		{Time: base.Add(2 * time.Second), Kind: KindError, Text: `start failed: "driver" not loaded, 50%`},
	}
}

func TestWriteCSVRoundTripsThroughAParser(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteCSV(&buf, exportFixture()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("the export is not valid CSV: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("got %d rows, want a header and 3 records", len(rows))
	}
	if strings.Join(rows[0], ",") != strings.Join(csvHeader, ",") {
		t.Errorf("header = %v, want %v", rows[0], csvHeader)
	}

	// A connection record has to carry its fields as separate columns, or
	// there is no point exporting rather than copying the screen.
	conn := rows[2]
	want := map[string]string{
		"kind": "CONN", "message": "tunnelled", "application": "curl.exe",
		"pid": "4321", "target": "example.com:443", "rule": "Command shells",
		"action": "Proxy",
	}
	for col, value := range want {
		if got := field(t, rows[0], conn, col); got != value {
			t.Errorf("%s = %q, want %q", col, got, value)
		}
	}
	if got := field(t, rows[0], conn, "proxy"); !strings.Contains(got, "10.10.10.10:8080") {
		t.Errorf("proxy = %q, want the address in it", got)
	}

	// A quote, a comma and a percent sign in a message must survive intact.
	if got := field(t, rows[0], rows[3], "message"); got != `start failed: "driver" not loaded, 50%` {
		t.Errorf("message = %q, the quoting mangled it", got)
	}

	// An empty pid reads better than a zero that never was one.
	if got := field(t, rows[0], rows[1], "pid"); got != "" {
		t.Errorf("pid = %q for a record with no process, want it blank", got)
	}
}

// The timestamp is the whole point of a troubleshooting export, so it has to
// be unambiguous: a date, and the offset it was recorded at. It stops at
// seconds, matching the log page and the console.
func TestWriteCSVTimestampsAreAbsoluteAndWholeSeconds(t *testing.T) {
	var buf bytes.Buffer
	rec := Record{Time: time.Date(2026, 8, 2, 20, 15, 30, 400_000_000, time.FixedZone("CEST", 2*3600))}
	if err := WriteCSV(&buf, []Record{rec}); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if got := rows[1][0]; got != "2026-08-02T20:15:30+02:00" {
		t.Errorf("time = %q, want an RFC 3339 stamp with the offset and no fraction", got)
	}
}

// One format everywhere, so the screen, the console and an export never
// disagree about what time something happened.
func TestClockMatchesTheLineFormat(t *testing.T) {
	when := time.Date(2026, 8, 2, 23, 59, 34, 859_000_000, time.UTC)
	if got := Clock(when); got != "23:59:34" {
		t.Errorf("Clock = %q, want 23:59:34", got)
	}
	if line := (Record{Time: when, Text: "x"}).Line(); !strings.HasPrefix(line, Clock(when)+" ") {
		t.Errorf("Line = %q, want it to start with %q", line, Clock(when))
	}
}

func TestWriteCSVOfAnEmptyLogIsJustTheHeader(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteCSV(&buf, nil); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Errorf("got %d rows, want the header alone", len(rows))
	}
}

// Two exports in the same session must not overwrite each other, and the
// newest must sort last in a folder listing.
func TestExportNameIsStampedAndSortable(t *testing.T) {
	at := time.Date(2026, 8, 2, 20, 15, 30, 0, time.UTC)
	got := ExportName(at)
	if got != "goxifier-log-20260802-201530.csv" {
		t.Errorf("ExportName = %q", got)
	}
	later := ExportName(at.Add(time.Second))
	if later <= got {
		t.Errorf("%q does not sort after %q", later, got)
	}
	if !strings.HasSuffix(got, ".csv") {
		t.Error("the export is not named as a CSV file")
	}
}

// field looks a column up by name so the assertions do not depend on the
// column order.
func field(t *testing.T, header, row []string, name string) string {
	t.Helper()
	for i, h := range header {
		if h == name && i < len(row) {
			return row[i]
		}
	}
	t.Fatalf("no column called %q", name)
	return ""
}
