//go:build windows

package process

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMariaDBCleanShutdown needs a MariaDB with an initialised data dir:
// XHIN_TEST_MARIADB=<folder with bin\mysqld.exe and data\>. CI sets it.
func TestMariaDBCleanShutdown(t *testing.T) {
	dir := os.Getenv("XHIN_TEST_MARIADB")
	if dir == "" {
		t.Skip("XHIN_TEST_MARIADB not set")
	}
	var mu sync.Mutex
	var lines []string
	s := &Service{
		Name:    "MySQL",
		ExePath: filepath.Join(dir, "bin", "mysqld.exe"),
		Args:    []string{"--datadir=" + filepath.Join(dir, "data"), "--port=3399", "--console"},
		Port:    3399,
		WorkDir: filepath.Join(dir, "bin"),
	}
	s.SetLogger(func(l string) { mu.Lock(); lines = append(lines, l); mu.Unlock() })
	logText := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(lines, "\n") }
	waitFor := func(what string, d time.Duration) {
		t.Helper()
		end := time.Now().Add(d)
		for time.Now().Before(end) {
			if strings.Contains(logText(), what) {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Fatalf("no %q in log:\n%s", what, logText())
	}

	for round := 1; round <= 2; round++ {
		mu.Lock()
		lines = nil
		mu.Unlock()
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		waitFor("ready for connections", 60*time.Second)
		if round == 2 && strings.Contains(logText(), "crash recovery") {
			t.Fatalf("crash recovery after a clean stop:\n%s", logText())
		}
		if err := s.Stop(); err != nil {
			t.Fatal(err)
		}
		if s.Running() {
			t.Fatal("still running after Stop")
		}
		waitFor("exited cleanly", 10*time.Second)
		if !strings.Contains(logText(), "shutting down cleanly") || strings.Contains(logText(), "stopping it hard") {
			t.Fatalf("round %d: not a clean shutdown:\n%s", round, logText())
		}
		t.Logf("round %d:\n%s", round, logText())
	}
}
