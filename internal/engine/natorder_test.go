package engine

import (
	"net/netip"
	"testing"

	"goxifier/internal/config"
	"goxifier/internal/logx"
)

// The connection view is redrawn several times a second from this snapshot, so
// its order has to hold still. Ranging over the map gave a fresh order every
// time, which showed up as the whole table reshuffling itself while the user
// was reading it.
func TestSnapshotKeepsTheOrderFlowsAppearedIn(t *testing.T) {
	tbl := newNATTable()
	const n = 64 // enough that map iteration would visibly shuffle
	for i := 0; i < n; i++ {
		tbl.put(&natEntry{key: uint32(i)})
	}

	// Several rounds: one pass could come out in order by luck.
	for round := 0; round < 5; round++ {
		got := tbl.snapshot()
		if len(got) != n {
			t.Fatalf("round %d: got %d entries, want %d", round, len(got), n)
		}
		for i, e := range got {
			if e.key != uint32(i) {
				t.Fatalf("round %d: position %d holds flow %d, want %d", round, i, e.key, i)
			}
		}
	}
}

// A flow ending must not move the ones around it, and the flow that replaces
// it belongs at the end rather than in the gap it left.
func TestOrderSurvivesFlowsComingAndGoing(t *testing.T) {
	tbl := newNATTable()
	for i := 0; i < 6; i++ {
		tbl.put(&natEntry{key: uint32(i)})
	}
	tbl.delete(2)
	tbl.delete(4)
	tbl.put(&natEntry{key: 99})

	want := []uint32{0, 1, 3, 5, 99}
	got := tbl.snapshot()
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d", len(got), len(want))
	}
	for i, e := range got {
		if e.key != want[i] {
			t.Errorf("position %d holds flow %d, want %d", i, e.key, want[i])
		}
	}
}

// A port can be reused once its flow is gone. The entry that reuses it is a
// new arrival and goes to the end, rather than inheriting the place of the one
// that held the port before.
func TestAReusedPortGoesToTheEnd(t *testing.T) {
	tbl := newNATTable()
	tbl.put(&natEntry{key: 1})
	tbl.put(&natEntry{key: 2})
	tbl.put(&natEntry{key: 3})
	tbl.delete(1)
	tbl.put(&natEntry{key: 1})

	got := tbl.snapshot()
	want := []uint32{2, 3, 1}
	for i, e := range got {
		if e.key != want[i] {
			t.Errorf("position %d holds flow %d, want %d", i, e.key, want[i])
		}
	}
}

// The order has to survive the trip through the rows the interface draws.
func TestConnectionsAreReportedInOrder(t *testing.T) {
	e := New(logx.New(20))
	e.Apply(&config.Config{
		Profiles:      []config.Profile{{Name: "t", DefaultAction: config.ActionDirect}},
		ActiveProfile: "t",
	})
	for i := 0; i < 32; i++ {
		e.nat.put(&natEntry{
			key: uint32(i), app: "app",
			dstIP: netip.MustParseAddr("203.0.113.1"), dstPort: uint16(1000 + i),
		})
	}
	for round := 0; round < 3; round++ {
		rows := e.Connections()
		if len(rows) != 32 {
			t.Fatalf("got %d rows, want 32", len(rows))
		}
		for i, r := range rows {
			want := ":" + itoa(1000+i)
			if len(r.Target) < len(want) || r.Target[len(r.Target)-len(want):] != want {
				t.Fatalf("round %d: row %d is %q, want the flow on port %d", round, i, r.Target, 1000+i)
			}
		}
	}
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
