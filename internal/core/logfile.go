//go:build windows

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The activity log is also written to <base>\logs\xhingoampp.log, so what
// happened can be read afterwards, and so a background instance, which has
// no window, can be followed at all. At 5 MB the file moves to
// xhingoampp.log.1 and a new one starts.

const logFileMax = 5 << 20

var logFile struct {
	sync.Mutex
	path string
	f    *os.File
	size int64
}

// EnableLogFile starts writing the log to dir\xhingoampp.log, beginning
// with the lines logged so far.
func EnableLogFile(dir, mode string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	logFile.Lock()
	logFile.path = filepath.Join(dir, "xhingoampp.log")
	err := openLogFileLocked()
	logFile.Unlock()
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	writeLogFile(fmt.Sprintf("---- Xhin GoAmpp %s started (%s mode, pid %d, %s\\%s on %s)",
		Version, mode, os.Getpid(), os.Getenv("USERDOMAIN"), os.Getenv("USERNAME"), host))
	for _, l := range App.LogSnapshot() {
		writeLogFile(l)
	}
	return nil
}

func openLogFileLocked() error {
	f, err := os.OpenFile(logFile.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	logFile.f = f
	if fi, err := f.Stat(); err == nil {
		logFile.size = fi.Size()
	}
	return nil
}

// writeLogFile appends one line, with the date, rotating when the file is full.
func writeLogFile(line string) {
	logFile.Lock()
	defer logFile.Unlock()
	if logFile.f == nil {
		return
	}
	if logFile.size > logFileMax {
		logFile.f.Close()
		_ = os.Remove(logFile.path + ".1")
		_ = os.Rename(logFile.path, logFile.path+".1")
		if err := openLogFileLocked(); err != nil {
			logFile.f = nil
			return
		}
		logFile.size = 0
	}
	entry := time.Now().Format("2006-01-02 ") + strings.TrimRight(line, "\r\n") + "\r\n"
	if !strings.HasPrefix(line, "---- ") && len(line) > 10 && line[2] == ':' && line[5] == ':' {
		// AppendLog lines already start with the time.
	} else {
		entry = time.Now().Format("2006-01-02 15:04:05  ") + strings.TrimRight(line, "\r\n") + "\r\n"
	}
	n, _ := logFile.f.WriteString(entry)
	logFile.size += int64(n)
}

// LogFilePath is the current log file, or "" when it is not written.
func LogFilePath() string {
	logFile.Lock()
	defer logFile.Unlock()
	if logFile.f == nil {
		return ""
	}
	return logFile.path
}
