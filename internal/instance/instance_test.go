//go:build windows

package instance

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestLockOwnership(t *testing.T) {
	dir := t.TempDir()
	l, owner, err := Acquire(dir, ModeBackground)
	if err != nil {
		t.Fatal(err)
	}
	if owner.PID != os.Getpid() || owner.Mode != ModeBackground {
		t.Fatalf("owner = %+v", owner)
	}
	// A second claim fails and names the owner.
	l2, seen, err := Acquire(dir, ModeWindow)
	if !errors.Is(err, ErrBusy) || l2 != nil {
		t.Fatalf("second Acquire: lock=%v err=%v", l2, err)
	}
	if seen.PID != os.Getpid() || seen.Mode != ModeBackground {
		t.Fatalf("seen owner = %+v", seen)
	}
	// Released: free again, also for WaitAcquire.
	go func() { time.Sleep(700 * time.Millisecond); l.Release() }()
	l3, err := WaitAcquire(dir, ModeWindow, 10*time.Second)
	if err != nil {
		t.Fatalf("WaitAcquire after release: %v", err)
	}
	l3.Release()
}

func TestStopAndTakeoverMarks(t *testing.T) {
	dir := t.TempDir()
	if StopRequested(dir) {
		t.Fatal("stop requested in an empty folder")
	}
	if err := RequestStop(dir); err != nil || !StopRequested(dir) {
		t.Fatalf("RequestStop: %v", err)
	}
	ClearStop(dir)
	if StopRequested(dir) {
		t.Fatal("stop not cleared")
	}
	MarkTakeover(dir)
	if !TookOver(dir) || TookOver(dir) {
		t.Fatal("takeover mark not reported exactly once")
	}
}

func TestInteractiveRuns(t *testing.T) {
	t.Logf("Interactive() = %v, session %d", Interactive(), currentSession())
}
