//go:build windows

// Package instance makes sure one Xhin GoAmpp process at a time manages an
// installation: starting and stopping its services, sweeping leftover
// processes and running the schedules. A background instance (started by
// Task Scheduler without anyone signed in) and a window instance would
// otherwise stop each other's services and run every backup twice.
//
// The owner holds an exclusive lock on <base>\xhingoampp.lock for as long
// as it runs; Windows drops the lock when the process ends, however it
// ends. A file lock works across user sessions and accounts without special
// privileges, unlike a Global\ mutex.
package instance

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ModeWindow     = "window"
	ModeBackground = "background"

	lockName     = "xhingoampp.lock"
	ownerName    = "xhingoampp.owner"
	stopName     = "xhingoampp.stop"
	takeoverName = "xhingoampp.takeover"
	waiterName   = "xhingoampp.waiter"
)

// Owner describes the process that holds the lock.
type Owner struct {
	PID     int       `json:"pid"`
	Mode    string    `json:"mode"`
	User    string    `json:"user"`
	Session uint32    `json:"session"`
	Started time.Time `json:"started"`
}

// Lock is held by the owning process until Release or exit.
type Lock struct {
	h       windows.Handle
	baseDir string
}

// ErrBusy means another process owns the installation.
var ErrBusy = errors.New("another Xhin GoAmpp process manages this installation")

// Acquire takes ownership of baseDir. When another process holds it, it
// returns ErrBusy and that process's Owner, as far as it is known.
func Acquire(baseDir, mode string) (*Lock, Owner, error) {
	name, err := windows.UTF16PtrFromString(filepath.Join(baseDir, lockName))
	if err != nil {
		return nil, Owner{}, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, Owner{}, err
	}
	var ol windows.Overlapped
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if err != nil {
		windows.CloseHandle(h)
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
			owner, _ := ReadOwner(baseDir)
			return nil, owner, ErrBusy
		}
		return nil, Owner{}, err
	}
	l := &Lock{h: h, baseDir: baseDir}
	owner := Owner{PID: os.Getpid(), Mode: mode, User: currentUser(), Session: currentSession(), Started: time.Now()}
	if data, err := json.MarshalIndent(owner, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(baseDir, ownerName), data, 0o644)
	}
	return l, owner, nil
}

// Release gives up ownership.
func (l *Lock) Release() {
	if l == nil || l.h == 0 {
		return
	}
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(l.h, 0, 1, 0, &ol)
	windows.CloseHandle(l.h)
	l.h = 0
	_ = os.Remove(filepath.Join(l.baseDir, ownerName))
}

// ReadOwner reads what the current owner wrote about itself.
func ReadOwner(baseDir string) (Owner, error) {
	var o Owner
	data, err := os.ReadFile(filepath.Join(baseDir, ownerName))
	if err != nil {
		return o, err
	}
	err = json.Unmarshal(data, &o)
	return o, err
}

// WaitAcquire retries Acquire until it succeeds or timeout passes.
func WaitAcquire(baseDir, mode string, timeout time.Duration) (*Lock, error) {
	deadline := time.Now().Add(timeout)
	for {
		l, _, err := Acquire(baseDir, mode)
		if err == nil {
			return l, nil
		}
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// RequestStop asks the owner to stop its services and exit. The owner polls
// for the request; a file works across sessions and accounts.
func RequestStop(baseDir string) error {
	return os.WriteFile(filepath.Join(baseDir, stopName), []byte(time.Now().Format(time.RFC3339)), 0o644)
}

// StopRequested reports whether RequestStop was called.
func StopRequested(baseDir string) bool {
	_, err := os.Stat(filepath.Join(baseDir, stopName))
	return err == nil
}

// ClearStop removes a stop request.
func ClearStop(baseDir string) { _ = os.Remove(filepath.Join(baseDir, stopName)) }

// MarkTakeover records that a window took over from the background
// instance, so the background task is started again when the window quits
// (also after the window restarted itself for an update).
func MarkTakeover(baseDir string) {
	_ = os.WriteFile(filepath.Join(baseDir, takeoverName), []byte(time.Now().Format(time.RFC3339)), 0o644)
}

// TookOver reports and clears the takeover mark.
func TookOver(baseDir string) bool {
	p := filepath.Join(baseDir, takeoverName)
	if _, err := os.Stat(p); err != nil {
		return false
	}
	_ = os.Remove(p)
	return true
}

// CurrentUser is DOMAIN\\user of this process.
func CurrentUser() string { return currentUser() }

func currentUser() string {
	u := os.Getenv("USERNAME")
	if d := os.Getenv("USERDOMAIN"); d != "" && u != "" {
		return d + `\` + u
	}
	return u
}

func currentSession() uint32 {
	var s uint32
	_ = windows.ProcessIdToSessionId(uint32(os.Getpid()), &s)
	return s
}

// ---- is there a desktop to show a window on? ----

var (
	user32                        = windows.NewLazySystemDLL("user32.dll")
	procGetProcessWindowStation   = user32.NewProc("GetProcessWindowStation")
	procGetUserObjectInformationW = user32.NewProc("GetUserObjectInformationW")
	procGetSystemMetrics          = user32.NewProc("GetSystemMetrics")
)

const (
	uoiFlags    = 1
	wsfVisible  = 0x0001
	smCMonitors = 80
)

type userObjectFlags struct {
	inherit  int32
	reserved int32
	flags    uint32
}

// Interactive reports whether this process can show a window: it runs on
// a visible window station (not the hidden one Task Scheduler and services
// use when nobody is signed in), outside session 0, with a monitor.
func Interactive() bool {
	if currentSession() == 0 {
		return false
	}
	ws, _, _ := procGetProcessWindowStation.Call()
	if ws != 0 {
		var f userObjectFlags
		var need uint32
		ok, _, _ := procGetUserObjectInformationW.Call(ws, uoiFlags, uintptr(unsafe.Pointer(&f)), unsafe.Sizeof(f), uintptr(unsafe.Pointer(&need)))
		if ok != 0 && f.flags&wsfVisible == 0 {
			return false
		}
	}
	if n, _, _ := procGetSystemMetrics.Call(smCMonitors); n == 0 {
		return false
	}
	return true
}

// Peek reports whether another process owns baseDir, and who, without
// keeping the lock: when it is free, it is taken and given back at once.
func Peek(baseDir string) (busy bool, owner Owner) {
	l, o, err := Acquire(baseDir, "peek")
	if err == nil {
		l.Release()
		return false, Owner{}
	}
	return errors.Is(err, ErrBusy), o
}

// MarkWaiter records the pid of the background process waiting to resume.
func MarkWaiter(baseDir string) {
	_ = os.WriteFile(filepath.Join(baseDir, waiterName), []byte(strconv.Itoa(os.Getpid())), 0o644)
}

// ClearWaiter removes the mark when it is this process's.
func ClearWaiter(baseDir string) {
	p := filepath.Join(baseDir, waiterName)
	if data, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(data)) == strconv.Itoa(os.Getpid()) {
		_ = os.Remove(p)
	}
}

// WaiterAlive reports whether a background process waits to resume.
func WaiterAlive(baseDir string) bool {
	data, err := os.ReadFile(filepath.Join(baseDir, waiterName))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	return processAlive(uint32(pid))
}

func processAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		// Another account's or an elevated process cannot be opened, but
		// it exists; a pid that is gone gives ERROR_INVALID_PARAMETER.
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == 0x102 // WAIT_TIMEOUT: still running
}
