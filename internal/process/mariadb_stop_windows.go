//go:build windows

package process

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// MariaDB (mysqld.exe / mariadbd.exe) on Windows creates the event
// "MySQLShutdown<pid>"; setting it makes the server shut down cleanly,
// the same way the Windows service and mariadb-admin shutdown do, but
// without a password. A hard kill instead forces crash recovery at the
// next start and aborts transactions that are running.

// mariaDBStopTimeout is how long a clean shutdown may take before Stop
// falls back to killing the process.
var mariaDBStopTimeout = 60 * time.Second

func (s *Service) isMariaDB() bool {
	if s.Name == "MySQL" || s.Name == "MariaDB" {
		return true
	}
	base := strings.ToLower(filepath.Base(s.ExePath))
	return base == "mysqld.exe" || base == "mariadbd.exe"
}

// signalMariaDBShutdown sets the server's shutdown event.
func signalMariaDBShutdown(pid int) error {
	name, _ := windows.UTF16PtrFromString(fmt.Sprintf("MySQLShutdown%d", pid))
	const eventModifyState = 0x0002
	h, err := windows.OpenEvent(eventModifyState, false, name)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

// stopMariaDBCleanly asks the server to shut down and waits until gone()
// reports the process has exited. It returns false when the request could
// not be made or the server did not stop in time.
func (s *Service) stopMariaDBCleanly(pid int, gone func() bool) bool {
	if err := signalMariaDBShutdown(pid); err != nil {
		s.log("clean shutdown not possible (%v); stopping it hard", err)
		return false
	}
	s.log("shutting down cleanly (pid %d)...", pid)
	deadline := time.Now().Add(mariaDBStopTimeout)
	for time.Now().Before(deadline) {
		if gone() {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.log("no clean shutdown after %s; stopping it hard", mariaDBStopTimeout)
	return false
}
