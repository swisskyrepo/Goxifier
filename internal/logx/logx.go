// Package logx collects engine events for the live log and connection views.
package logx

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"
)

// Kind classifies a record so the UI can colour or filter it.
type Kind int

const (
	KindInfo Kind = iota
	KindWarn
	KindError
	KindConn
)

func (k Kind) String() string {
	switch k {
	case KindWarn:
		return "WARN"
	case KindError:
		return "ERROR"
	case KindConn:
		return "CONN"
	}
	return "INFO"
}

// Record is one line in the log. The connection fields are only populated for
// KindConn records.
type Record struct {
	Time time.Time
	Kind Kind
	Text string

	App    string
	PID    uint32
	Target string
	Rule   string
	Action string
	Proxy  string
}

// clockFormat is the time of day shown against a record, and stampFormat is
// its dated form for an export. Both stop at seconds: sub-second digits make
// the column harder to read at a glance and answer a question nobody asks of a
// routing decision.
const (
	clockFormat = "15:04:05"
	stampFormat = "2006-01-02T15:04:05Z07:00"
)

// Clock renders a record's time of day the way the log page shows it, so the
// screen, the console and an export never disagree about the format.
func Clock(t time.Time) string { return t.Format(clockFormat) }

// Line renders the record as one line for a console or a log file. It lives
// here rather than in the command so that it can be tested: an executable that
// carries the elevation manifest cannot be run as a test binary.
func (r Record) Line() string {
	line := r.Time.Format(clockFormat) + " [" + r.Kind.String() + "] "
	if r.Target != "" {
		if r.App != "" {
			line += r.App + " -> "
		}
		line += r.Target + " (" + r.Rule + "/" + r.Action
		if r.Proxy != "" {
			line += " via " + r.Proxy
		}
		line += ") "
	}
	return line + r.Text
}

// csvHeader names the columns of an exported log. The connection fields are
// separate columns rather than folded into the message, because the point of
// exporting is to sort and filter somewhere else.
var csvHeader = []string{
	"time", "kind", "message", "application", "pid", "target", "rule", "action", "proxy",
}

// WriteCSV writes records as CSV, newest last, with a header row.
//
// Times are RFC 3339 with the machine's offset: a log read on a different
// machine, or after the clocks change, still says when things happened.
// Spreadsheets read it as a date.
func WriteCSV(w io.Writer, records []Record) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}
	for _, r := range records {
		pid := ""
		if r.PID != 0 {
			pid = strconv.FormatUint(uint64(r.PID), 10)
		}
		if err := cw.Write([]string{
			r.Time.Format(stampFormat),
			r.Kind.String(),
			r.Text,
			r.App,
			pid,
			r.Target,
			r.Rule,
			r.Action,
			r.Proxy,
		}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// ExportName is the file name to write an export to, stamped with the time so
// two exports never collide and the newest is obvious in a folder listing.
func ExportName(at time.Time) string {
	return "goxifier-log-" + at.Format("20060102-150405") + ".csv"
}

// Log is a bounded ring of records with fan-out to live subscribers.
type Log struct {
	mu     sync.Mutex
	buf    []Record
	max    int
	subs   map[int]func(Record)
	nextID int
}

// New returns a log that retains at most max records.
func New(max int) *Log {
	if max <= 0 {
		max = 2000
	}
	return &Log{max: max, subs: make(map[int]func(Record))}
}

// Subscribe registers fn to receive every subsequent record. The returned
// function unsubscribes. fn is called with the log's lock released, but from
// arbitrary goroutines, so a GUI callback must marshal to the UI thread.
func (l *Log) Subscribe(fn func(Record)) (cancel func()) {
	l.mu.Lock()
	id := l.nextID
	l.nextID++
	l.subs[id] = fn
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		delete(l.subs, id)
		l.mu.Unlock()
	}
}

func (l *Log) add(r Record) {
	r.Time = time.Now()
	l.mu.Lock()
	l.buf = append(l.buf, r)
	if len(l.buf) > l.max {
		// Drop the oldest quarter at once so this is amortised, not per-record.
		drop := len(l.buf) - l.max + l.max/4
		l.buf = append(l.buf[:0], l.buf[drop:]...)
	}
	subs := make([]func(Record), 0, len(l.subs))
	for _, fn := range l.subs {
		subs = append(subs, fn)
	}
	l.mu.Unlock()
	for _, fn := range subs {
		fn(r)
	}
}

// Infof, Warnf and Errorf record a formatted message.
func (l *Log) Infof(format string, a ...any) {
	l.add(Record{Kind: KindInfo, Text: fmt.Sprintf(format, a...)})
}

func (l *Log) Warnf(format string, a ...any) {
	l.add(Record{Kind: KindWarn, Text: fmt.Sprintf(format, a...)})
}

func (l *Log) Errorf(format string, a ...any) {
	l.add(Record{Kind: KindError, Text: fmt.Sprintf(format, a...)})
}

// Conn records a routing decision or connection outcome.
func (l *Log) Conn(r Record) {
	r.Kind = KindConn
	l.add(r)
}

// Snapshot copies the retained records, oldest first.
func (l *Log) Snapshot() []Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Record, len(l.buf))
	copy(out, l.buf)
	return out
}

// TeeToFile appends every subsequent record to path. It is the only way to see
// what an elevated run did, because a process started through the UAC prompt
// cannot inherit the caller's redirected output.
//
// Closing the returned value stops the tee and releases the file. The
// application keeps it open for its whole run, but Windows holds a lock on an
// open file, so anything that needs to move or delete the log has to be able
// to let go of it first.
func TeeToFile(l *Log, path string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open log file %s: %w", path, err)
	}
	var mu sync.Mutex
	cancel := l.Subscribe(func(r Record) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintln(f, r.Line())
	})
	return closerFunc(func() error {
		cancel()
		mu.Lock()
		defer mu.Unlock()
		return f.Close()
	}), nil
}

type closerFunc func() error

func (c closerFunc) Close() error { return c() }

// Clear discards all retained records.
func (l *Log) Clear() {
	l.mu.Lock()
	l.buf = l.buf[:0]
	l.mu.Unlock()
}
