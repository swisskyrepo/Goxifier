package logx

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecordsAreRetainedInOrder(t *testing.T) {
	l := New(10)
	l.Infof("first")
	l.Warnf("second %d", 2)
	l.Errorf("third")

	got := l.Snapshot()
	if len(got) != 3 {
		t.Fatalf("got %d records, want 3", len(got))
	}
	want := []struct {
		kind Kind
		text string
	}{
		{KindInfo, "first"},
		{KindWarn, "second 2"},
		{KindError, "third"},
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Text != w.text {
			t.Errorf("record %d = %v %q, want %v %q", i, got[i].Kind, got[i].Text, w.kind, w.text)
		}
	}
}

// The log is the only thing holding connection history for a long-running
// engine, so it has to stay bounded.
func TestBufferStaysBounded(t *testing.T) {
	const max = 50
	l := New(max)
	for i := 0; i < 10*max; i++ {
		l.Infof("entry %d", i)
	}
	got := l.Snapshot()
	if len(got) > max {
		t.Fatalf("retained %d records, want at most %d", len(got), max)
	}
	// Whatever survives must be the most recent entries, still in order.
	last := got[len(got)-1].Text
	if last != "entry 499" {
		t.Errorf("newest retained record is %q, want the last one written", last)
	}
	for i := 1; i < len(got); i++ {
		if !got[i].Time.After(got[i-1].Time) && got[i].Time != got[i-1].Time {
			t.Errorf("record %d is older than its predecessor", i)
		}
	}
}

func TestSnapshotIsACopy(t *testing.T) {
	l := New(10)
	l.Infof("original")
	snap := l.Snapshot()
	snap[0].Text = "mutated"

	if l.Snapshot()[0].Text != "original" {
		t.Error("mutating a snapshot changed the log's own copy")
	}
}

func TestSubscribersSeeSubsequentRecordsOnly(t *testing.T) {
	l := New(10)
	l.Infof("before subscribing")

	var mu sync.Mutex
	var seen []string
	cancel := l.Subscribe(func(r Record) {
		mu.Lock()
		seen = append(seen, r.Text)
		mu.Unlock()
	})

	l.Infof("after subscribing")
	cancel()
	l.Infof("after cancelling")

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || seen[0] != "after subscribing" {
		t.Errorf("subscriber saw %v, want exactly [after subscribing]", seen)
	}
}

func TestConnRecordsCarryTheirFields(t *testing.T) {
	l := New(10)
	l.Conn(Record{
		App: "curl.exe", PID: 1234, Target: "example.com:443",
		Rule: "Command shells", Action: "Proxy", Proxy: "LAN SOCKS5", Text: "open",
	})
	got := l.Snapshot()[0]
	if got.Kind != KindConn {
		t.Errorf("Kind = %v, want KindConn", got.Kind)
	}
	if got.App != "curl.exe" || got.PID != 1234 || got.Rule != "Command shells" {
		t.Errorf("connection fields were not preserved: %+v", got)
	}
	if got.Time.IsZero() {
		t.Error("the record was not timestamped")
	}
}

func TestClearEmptiesTheBuffer(t *testing.T) {
	l := New(10)
	l.Infof("something")
	l.Clear()
	if got := l.Snapshot(); len(got) != 0 {
		t.Errorf("Clear left %d records", len(got))
	}
	// The log must still work afterwards.
	l.Infof("again")
	if got := l.Snapshot(); len(got) != 1 {
		t.Errorf("logging after Clear produced %d records, want 1", len(got))
	}
}

func TestKindNames(t *testing.T) {
	for kind, want := range map[Kind]string{
		KindInfo: "INFO", KindWarn: "WARN", KindError: "ERROR", KindConn: "CONN",
	} {
		if got := kind.String(); got != want {
			t.Errorf("Kind(%d).String() = %q, want %q", kind, got, want)
		}
	}
}

// Engine goroutines write to the log while the interface reads it, so writing,
// subscribing and snapshotting must all be safe together. Run with -race to
// get the most out of this.
func TestConcurrentUseIsSafe(t *testing.T) {
	l := New(100)
	stop := make(chan struct{})
	readerDone := make(chan struct{})

	// The reader runs until told to stop, so it is deliberately not part of
	// the group the test waits on.
	go func() {
		defer close(readerDone)
		for {
			select {
			case <-stop:
				return
			default:
				l.Snapshot()
			}
		}
	}()

	var writers sync.WaitGroup
	for i := 0; i < 4; i++ {
		writers.Add(1)
		go func(n int) {
			defer writers.Done()
			for j := 0; j < 200; j++ {
				l.Infof("writer %d entry %d", n, j)
			}
		}(i)
	}
	writers.Add(1)
	go func() {
		defer writers.Done()
		for j := 0; j < 50; j++ {
			cancel := l.Subscribe(func(Record) {})
			cancel()
		}
	}()

	done := make(chan struct{})
	go func() {
		writers.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("writers did not finish; the log is probably deadlocked")
	}
	close(stop)
	<-readerDone

	if got := l.Snapshot(); len(got) > 100 {
		t.Errorf("buffer grew to %d under concurrent writes", len(got))
	}
}

// ------------------------------------------------------------------ Line ---

func TestRecordLine(t *testing.T) {
	when := time.Date(2026, 8, 2, 15, 4, 5, 123000000, time.UTC)

	// Whole seconds: the sub-second digits were noise in a column that is read
	// at a glance.
	plain := Record{Time: when, Kind: KindInfo, Text: "Engine started"}.Line()
	if !strings.HasPrefix(plain, "15:04:05 [INFO] ") {
		t.Errorf("plain record = %q, want a whole-second timestamp and kind prefix", plain)
	}
	if !strings.HasSuffix(plain, "Engine started") {
		t.Errorf("plain record = %q, want the message at the end", plain)
	}

	conn := Record{
		Time: when, Kind: KindConn,
		App: "curl.exe", Target: "ipinfo.io [34.117.59.81:80]",
		Rule: "Command shells", Action: "Proxy", Proxy: "LAN SOCKS5",
		Text: "open",
	}.Line()
	for _, want := range []string{"curl.exe", "ipinfo.io", "Command shells", "Proxy", "via LAN SOCKS5", "open"} {
		if !strings.Contains(conn, want) {
			t.Errorf("connection record = %q, missing %q", conn, want)
		}
	}
}

// A decision the engine could not attribute still has a target, and losing it
// from the line is what made that class of leak invisible in the first place.
func TestLineKeepsTheTargetWithoutAnApplication(t *testing.T) {
	got := Record{
		Kind: KindConn, Target: "1.2.3.4:443", Rule: "Default", Action: "Direct",
		Text: "sent direct",
	}.Line()
	for _, want := range []string{"1.2.3.4:443", "Default"} {
		if !strings.Contains(got, want) {
			t.Errorf("line = %q, missing %q", got, want)
		}
	}
}

func TestLineOmitsAnAbsentProxy(t *testing.T) {
	got := Record{
		Kind: KindConn, App: "curl.exe", Target: "1.2.3.4:80",
		Rule: "Local network", Action: "Direct", Text: "sent direct",
	}.Line()
	if strings.Contains(got, "via") {
		t.Errorf("line = %q, should not mention a proxy when none was used", got)
	}
}

// ------------------------------------------------------------- TeeToFile ---

func TestTeeToFileWritesEveryRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.log")
	l := New(100)
	closer, err := TeeToFile(l, path)
	if err != nil {
		t.Fatalf("TeeToFile: %v", err)
	}
	t.Cleanup(func() { closer.Close() })

	l.Infof("first")
	l.Errorf("second")

	// Subscribers are invoked synchronously, so the file is complete by now.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the log: %v", err)
	}
	for _, want := range []string{"first", "second", "[INFO]", "[ERROR]"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("log file = %q, missing %q", data, want)
		}
	}
}

func TestTeeToFileAppendsRatherThanTruncating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.log")
	if err := os.WriteFile(path, []byte("previous run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := New(10)
	closer, err := TeeToFile(l, path)
	if err != nil {
		t.Fatalf("TeeToFile: %v", err)
	}
	t.Cleanup(func() { closer.Close() })

	l.Infof("this run")

	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "previous run") {
		t.Error("TeeToFile truncated the existing log")
	}
	if !strings.Contains(string(data), "this run") {
		t.Error("TeeToFile did not append the new record")
	}
}

// Windows keeps an open file locked, so the tee has to be releasable or the
// log can never be moved, rotated or deleted while the process lives.
func TestClosingTheTeeStopsItAndReleasesTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "engine.log")
	l := New(10)
	closer, err := TeeToFile(l, path)
	if err != nil {
		t.Fatalf("TeeToFile: %v", err)
	}
	l.Infof("before closing")

	if err := closer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	l.Infof("after closing")

	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "after closing") {
		t.Error("records were still written after the tee was closed")
	}

	// The file must no longer be locked.
	if err := os.Remove(path); err != nil {
		t.Errorf("the log file is still held open after Close: %v", err)
	}
}

func TestTeeToFileReportsAnUnwritablePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-dir", "engine.log")
	closer, err := TeeToFile(New(10), path)
	if err == nil {
		closer.Close()
		t.Error("TeeToFile accepted a path it cannot write")
	}
	if closer != nil {
		t.Error("TeeToFile returned a closer alongside an error")
	}
}

// A subscriber must not be called while the log holds its own lock, or a
// callback that touches the log would deadlock. The interface's subscriber
// does exactly this kind of work.
func TestSubscriberMayCallBackIntoTheLog(t *testing.T) {
	l := New(10)
	done := make(chan struct{})

	var once sync.Once
	cancel := l.Subscribe(func(r Record) {
		once.Do(func() {
			// Reading from inside the callback must not deadlock.
			l.Snapshot()
			close(done)
		})
	})
	defer cancel()

	l.Infof("trigger")

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a subscriber that reads the log deadlocked")
	}
}

func TestFormattingIsApplied(t *testing.T) {
	l := New(10)
	l.Errorf("could not open %s: %d", "file", 42)
	if got := l.Snapshot()[0].Text; !strings.Contains(got, "could not open file: 42") {
		t.Errorf("Text = %q, want the formatted message", got)
	}
}
