//go:build windows

// Xhin GoAmpp is a native Windows control panel for a local web stack.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"goampp/internal/core"
	"goampp/internal/glcheck"
	"goampp/internal/gui"
	"goampp/internal/instance"
	_ "goampp/internal/services"
	"goampp/internal/vhost"
)

func main() {
	// A self-update runs the new exe with --version to prove it starts.
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("Xhin GoAmpp " + core.Version)
		return
	}
	if vhost.HandleElevatedHostsHelper() {
		return
	}
	if hideRun() {
		return
	}

	exePath, err := os.Executable()
	if err != nil {
		die("executable path: " + err.Error())
	}
	exeDir := filepath.Dir(exePath)

	// Without a desktop (Task Scheduler with nobody signed in, a service
	// session) there is no screen for a window or a tray icon: run the
	// services and schedules in the background instead of crashing.
	background = hasArg("--background") || !instance.Interactive()

	// One process manages an installation; decide who before anything
	// touches the services (core.Init sweeps leftover processes).
	lock := acquireOwnership(exeDir)
	if lock == nil {
		return
	}
	defer lock.Release()

	if err := core.Init(exeDir); err != nil {
		die(err.Error())
	}
	mode := instance.ModeWindow
	if background {
		mode = instance.ModeBackground
	}
	if err := core.EnableLogFile(filepath.Join(exeDir, "logs"), mode); err != nil {
		core.App.AppendLog("log file: " + err.Error())
	}
	core.CleanupAfterSelfUpdate()
	core.SyncInstalledVersion(exeDir)
	for _, a := range os.Args[1:] {
		if from, ok := strings.CutPrefix(a, core.UpdatedFromFlag); ok {
			core.App.AppendLog(fmt.Sprintf("[self-update] updated from %s to %s", from, core.Version))
			core.Notify("app_updated", "Updated to "+core.Version,
				fmt.Sprintf("Xhin GoAmpp updated itself from %s to %s.\n\nRelease notes: %s", from, core.Version, core.AppReleasesPage()))
		}
	}

	if background {
		runBackground(exeDir)
		return
	}

	// The window needs OpenGL 2.1; a VM without 3D acceleration has none.
	// Find out before the GUI starts, and offer the software renderer.
	gl := glcheck.Prepare(exeDir)
	core.App.AppendLog(gl.String())
	if gl.Known && !gl.OK {
		if !core.HasTrayFlag() && glcheck.Offer(exeDir, gl, core.App.AppendLog) {
			core.SetRestarting()
			if err := glcheck.Restart(); err == nil {
				return // no services run yet, so nothing to stop
			}
		}
		gui.BeforeShow = func() bool {
			if !offerBusy.CompareAndSwap(false, true) {
				return false
			}
			go func() {
				defer offerBusy.Store(false)
				if glcheck.Offer(exeDir, gl, core.App.AppendLog) {
					gui.RestartApp(glcheck.Restart)
				}
			}()
			return false
		}
	}
	gui.Run(core.HasTrayFlag(), core.AutoStartServices)

	// The window took over from the background instance: hand back, unless
	// it is only restarting (self-update, software renderer).
	if !core.Restarting() && instance.TookOver(exeDir) {
		lock.Release()
		if instance.WaiterAlive(exeDir) {
			core.App.AppendLog("handing back: the waiting background instance takes over")
		} else {
			core.App.AppendLog("handing back: starting the background task")
			if err := instance.StartBackgroundTask(exePath, core.App.AppendLog); err != nil {
				core.App.AppendLog("background task: " + err.Error())
			}
		}
	}
}

var background bool

func hasArg(name string) bool {
	for _, a := range os.Args[1:] {
		if a == name {
			return true
		}
	}
	return false
}

// acquireOwnership makes this process the one that manages exeDir, or
// explains why not and returns nil.
func acquireOwnership(exeDir string) *instance.Lock {
	mode := instance.ModeWindow
	if background {
		mode = instance.ModeBackground
	}
	// A background instance that handed over waits here until the window
	// is gone (quit, signed out, crashed), then resumes by itself.
	if background && hasArg(waitFreeFlag) {
		return waitToResume(exeDir)
	}
	// After a restart the previous process may still be exiting.
	if hasArg("--restarted") || hasArgPrefix(core.UpdatedFromFlag) {
		if l, err := instance.WaitAcquire(exeDir, mode, 60*time.Second); err == nil {
			return l
		}
	}
	l, owner, err := instance.Acquire(exeDir, mode)
	if err == nil {
		return l
	}
	if !errors.Is(err, instance.ErrBusy) {
		die("cannot lock " + exeDir + ": " + err.Error())
		return nil
	}
	switch {
	case background && owner.Mode == instance.ModeWindow && !instance.WaiterAlive(exeDir):
		// The startup task while a window is open (started by hand, or just
		// created on the Startup page): wait and take over when it is gone.
		writeEarlyLog(exeDir, fmt.Sprintf("background start: the window (pid %d, %s) manages it for now", owner.PID, owner.User))
		return waitToResume(exeDir)
	case background:
		// Another background instance (or waiter) already handles it.
		writeEarlyLog(exeDir, fmt.Sprintf("background start skipped: already managed by %s (pid %d, %s)", owner.Mode, owner.PID, owner.User))
		return nil
	case owner.Mode == instance.ModeBackground && strings.EqualFold(owner.User, instance.CurrentUser()):
		// Same account (also the tray start at sign-in): take over without
		// asking. The background instance waits and resumes when this
		// window is gone.
		writeEarlyLog(exeDir, fmt.Sprintf("taking over from the background instance (pid %d)", owner.PID))
		return takeOver(exeDir, mode)
	case owner.Mode == instance.ModeBackground && core.HasTrayFlag():
		// Another account signed in: leave the background instance alone.
		writeEarlyLog(exeDir, "tray start skipped: Xhin GoAmpp runs in the background as "+owner.User)
		return nil
	case owner.Mode == instance.ModeBackground:
		since := ""
		if !owner.Started.IsZero() {
			since = " since " + owner.Started.Format("Mon 2 Jan 15:04")
		}
		answer := msgBox(fmt.Sprintf("Xhin GoAmpp is running in the background%s as %s, without a window. "+
			"It runs the services and the schedules.\r\n\r\n"+
			"Take over here, as %s? The background instance stops its services and waits; this window then "+
			"manages everything. When you quit or sign out, the background instance takes over again.\r\n\r\n"+
			"Yes = take over     No = leave it running", since, owner.User, instance.CurrentUser()),
			mbIconQuestion|windows.MB_YESNO)
		if answer != 6 { // IDYES
			return nil
		}
		return takeOver(exeDir, mode)
	default:
		who := owner.User
		if owner.PID != 0 {
			who = fmt.Sprintf("%s, pid %d", owner.User, owner.PID)
		}
		msgBox("Xhin GoAmpp is already open ("+who+"). Use its tray icon or window.", mbIconInformation|windows.MB_OK)
		return nil
	}
}

func hasArgPrefix(prefix string) bool {
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

// runBackground manages the services and schedules without a window until
// a window takes over (RequestStop) or the process is ended.
func runBackground(exeDir string) {
	core.App.AppendLog("running in the background without a window; log: " + core.LogFilePath())
	instance.ClearStop(exeDir)
	core.AutoStartServices()
	for !instance.StopRequested(exeDir) {
		time.Sleep(2 * time.Second)
	}
	core.App.AppendLog("a window takes over")
	for i := 0; i < 150 && core.MySQLBackupRunning(); i++ {
		if i == 0 {
			core.App.AppendLog("waiting for the running MySQL backup to finish")
		}
		time.Sleep(2 * time.Second)
	}
	core.App.AppendLog("stopping the services and waiting until the window is gone")
	core.StopAllServices()
	if err := startWaiter(); err != nil {
		core.App.AppendLog("cannot start the waiting background process: " + err.Error() +
			"; the background task starts again when the window quits")
	}
}

const waitFreeFlag = "--wait-free"

// startWaiter starts a fresh background process that waits for the window
// to go away. It is a new process, so it holds no schedules while it waits
// and reads the settings the window saved when it resumes.
func startWaiter() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--background", waitFreeFlag)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd.Start()
}

// waitToResume waits for the window that took over to be gone, then takes
// ownership back. It gives up when another background instance resumed
// first (for example the scheduled task).
func waitToResume(exeDir string) *instance.Lock {
	instance.MarkWaiter(exeDir)
	defer instance.ClearWaiter(exeDir)
	writeEarlyLog(exeDir, fmt.Sprintf("background (pid %d) waits until the window is gone", os.Getpid()))

	// The window takes the lock a moment after the old background process
	// exits; do not grab it in between.
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if busy, owner := instance.Peek(exeDir); busy && owner.Mode == instance.ModeWindow {
			break
		}
		time.Sleep(time.Second)
	}
	for {
		l, owner, err := instance.Acquire(exeDir, instance.ModeBackground)
		if err == nil {
			writeEarlyLog(exeDir, "the window is gone: background resumes")
			return l
		}
		if !errors.Is(err, instance.ErrBusy) {
			writeEarlyLog(exeDir, "background waiter: "+err.Error())
			return nil
		}
		if owner.Mode == instance.ModeBackground {
			writeEarlyLog(exeDir, fmt.Sprintf("background waiter steps aside: background pid %d resumed first", owner.PID))
			return nil
		}
		time.Sleep(3 * time.Second)
	}
}

// writeEarlyLog notes something before core.Init, straight into the log file.
func writeEarlyLog(exeDir, line string) {
	dir := filepath.Join(exeDir, "logs")
	_ = os.MkdirAll(dir, 0o755)
	f, err := os.OpenFile(filepath.Join(dir, "xhingoampp.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %s\r\n", time.Now().Format("2006-01-02 15:04:05"), line)
}

func msgBox(text string, flags uint32) int32 {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString("Xhin GoAmpp")
	r, _ := windows.MessageBox(0, t, c, flags|windows.MB_SETFOREGROUND)
	return r
}

var offerBusy atomic.Bool

// hideRun handles "goampp.exe --hide-run <exe> [args]": start a program with
// no console window and exit. Services use it for helpers that would
// otherwise flash a console.
func hideRun() bool {
	if len(os.Args) < 3 || os.Args[1] != "--hide-run" {
		return false
	}
	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}
	_ = cmd.Start()
	return true
}

// die reports a fatal startup error. It runs before the GUI exists, so it
// uses a plain Win32 message box.
func die(msg string) {
	if background {
		if exe, err := os.Executable(); err == nil {
			writeEarlyLog(filepath.Dir(exe), "fatal: "+msg)
		}
		os.Exit(1)
	}
	text, _ := windows.UTF16PtrFromString(msg)
	title, _ := windows.UTF16PtrFromString("Xhin GoAmpp — fatal error")
	_, _ = windows.MessageBox(0, text, title, windows.MB_ICONERROR|windows.MB_OK)
	os.Exit(1)
}

const (
	mbIconQuestion    = 0x20
	mbIconInformation = 0x40
)

// takeOver asks the background instance to hand over and waits for its
// lock. It may first finish a running MySQL backup, hence the long wait.
func takeOver(exeDir, mode string) *instance.Lock {
	if err := instance.RequestStop(exeDir); err != nil {
		die("cannot ask the background instance to stop: " + err.Error())
	}
	l, err := instance.WaitAcquire(exeDir, mode, 6*time.Minute)
	instance.ClearStop(exeDir)
	if err != nil {
		writeEarlyLog(exeDir, "take over failed: the background instance did not hand over")
		if !core.HasTrayFlag() {
			msgBox("The background instance did not hand over within 6 minutes. Try again, or end it in Task Scheduler.",
				windows.MB_ICONWARNING|windows.MB_OK)
		}
		return nil
	}
	instance.MarkTakeover(exeDir)
	return l
}
