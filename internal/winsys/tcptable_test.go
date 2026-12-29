package winsys

import (
	"io"
	"net"
	"testing"
	"time"
)

// A connection opened immediately after the connection table was last read
// must still be attributable. The engine only looks a port up when it first
// sees the flow, so a lookup answered from a snapshot taken microseconds
// earlier reports "no owner" and the connection is routed by the profile's
// default action instead of by the rule that should have matched it.
func TestLookupTCPPIDFindsAConnectionOpenedAfterTheLastLookup(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c) }()
		}
	}()

	// Prime the cache so that a recent snapshot exists.
	LookupTCPPID(1)

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	port := uint16(conn.LocalAddr().(*net.TCPAddr).Port)

	// No sleep: this is the race the engine hits on a burst of connections.
	pid, ok := LookupTCPPID(port)
	if !ok {
		t.Fatalf("port %d has no owner, but this process just opened it", port)
	}
	if pid != SelfPID {
		t.Errorf("port %d attributed to pid %d, want this process (%d)", port, pid, SelfPID)
	}
}

// Repeated lookups must keep working; the cache must not latch a stale answer.
func TestLookupTCPPIDStaysCorrectAcrossConnections(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c) }()
		}
	}()

	for i := 0; i < 5; i++ {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		port := uint16(conn.LocalAddr().(*net.TCPAddr).Port)
		pid, ok := LookupTCPPID(port)
		if !ok || pid != SelfPID {
			t.Errorf("connection %d on port %d: got pid %d ok=%v, want %d", i, port, pid, ok, SelfPID)
		}
		conn.Close()
	}
}

// Closing a connection that predates the engine depends on every field of the
// row, not just the port: SetTcpEntry names a connection by both endpoints.
func TestTCPFlowsReportsBothEndpointsAndOwner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c) }()
		}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	local := conn.LocalAddr().(*net.TCPAddr)
	remote := conn.RemoteAddr().(*net.TCPAddr)

	for _, f := range TCPFlows() {
		if f.Local.Port() != uint16(local.Port) || f.State != TCPStateEstablished {
			continue
		}
		if f.PID != SelfPID {
			t.Errorf("flow owner = %d, want this process (%d)", f.PID, SelfPID)
		}
		if got := f.Local.Addr().String(); got != "127.0.0.1" {
			t.Errorf("local address = %q, want 127.0.0.1", got)
		}
		if f.Remote.Port() != uint16(remote.Port) {
			t.Errorf("remote port = %d, want %d", f.Remote.Port(), remote.Port)
		}
		return
	}
	t.Fatalf("the connection this process just opened from port %d is not in the table", local.Port)
}

// The engine closes connections that were open before it started so the
// application reopens them through the proxy. If this stops working, those
// connections keep flowing outside the tunnel and the proxy appears ignored.
func TestCloseTCPFlowAbortsAnEstablishedConnection(t *testing.T) {
	if !IsElevated() {
		t.Skip("closing a connection needs administrator rights")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c) }()
		}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	local := conn.LocalAddr().(*net.TCPAddr)

	var flow Flow
	for _, f := range TCPFlows() {
		if f.PID == SelfPID && f.State == TCPStateEstablished && f.Local.Port() == uint16(local.Port) {
			flow = f
			break
		}
	}
	if flow.PID == 0 {
		t.Fatalf("the connection from port %d is not in the table", local.Port)
	}
	if err := CloseTCPFlow(flow); err != nil {
		t.Fatalf("CloseTCPFlow: %v", err)
	}

	// The socket is dead: reading or writing it must fail rather than block.
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Error("the connection still works after being closed")
	}
}

func TestListProcessesIncludesSelf(t *testing.T) {
	procs := ListProcesses()
	if len(procs) == 0 {
		t.Fatal("no processes enumerated")
	}
	for _, p := range procs {
		if p.PID == SelfPID {
			return
		}
	}
	t.Errorf("the running process (pid %d) was not in the list of %d", SelfPID, len(procs))
}

// The parent chain is what makes a command run from a shell match that shell's
// rule, so it must resolve for the running test process.
func TestAncestorsResolve(t *testing.T) {
	c := NewCache()
	info, ok := c.Get(SelfPID)
	if !ok {
		t.Fatal("could not read the running process")
	}
	if info.Name == "" {
		t.Error("the running process has no executable name")
	}
	if info.ParentPID == 0 {
		t.Fatal("the running process reports no parent")
	}
	pids, names := c.Ancestors(SelfPID)
	if len(pids) == 0 || len(names) == 0 {
		t.Fatal("the parent chain is empty; child-process rules cannot match")
	}
	if len(pids) != len(names) {
		t.Errorf("chain length mismatch: %d ids, %d names", len(pids), len(names))
	}
	if names[0] == "" {
		t.Error("the immediate parent has no name")
	}
}
