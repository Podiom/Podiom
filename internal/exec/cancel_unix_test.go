//go:build !windows

package exec

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCommandCancelKillsChildren checks that cancelling the context passed to
// Command kills the whole process group, not just the leader. The backgrounded
// sleep is a child the leader spawned; it must not survive the cancel.
func TestCommandCancelKillsChildren(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := Command(ctx, "sh", "-c", "sleep 120 & echo $!; sleep 120")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("reading child pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parsing child pid %q: %v", line, err)
	}
	// Do not leak the child if the assertion below fails.
	defer syscall.Kill(pid, syscall.SIGKILL)

	cancel()
	_ = cmd.Wait()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if pidGone(pid) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("child pid %d still alive after cancel: process group was not killed", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pidGone reports whether pid has exited. syscall.Kill with signal 0 reports
// whether the pid exists. Do not use os.FindProcess(...).Signal(nil): on Linux
// it returns nil for dead pids. A zombie also answers signal 0 until its parent
// reaps it, which may never happen in a container without an init process, so
// on Linux a zombie (state Z or X in /proc) counts as gone.
func pidGone(pid int) bool {
	if err := syscall.Kill(pid, 0); err == syscall.ESRCH {
		return true
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		// No /proc (e.g. macOS) or the pid vanished; the next Kill probe decides.
		return false
	}
	// Format: "pid (comm) state ..."; comm may contain spaces or parens, so
	// parse from the last ')'.
	s := string(stat)
	i := strings.LastIndex(s, ")")
	if i < 0 || i+2 >= len(s) {
		return false
	}
	state := s[i+2]
	return state == 'Z' || state == 'X'
}
