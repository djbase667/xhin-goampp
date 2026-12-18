//go:build windows

// Xhin GoAmpp is a native Windows control panel for a local web stack.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/sys/windows"

	"goampp/internal/core"
	"goampp/internal/glcheck"
	"goampp/internal/gui"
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
	if err := core.Init(exeDir); err != nil {
		die(err.Error())
	}
	core.CleanupAfterSelfUpdate()
	for _, a := range os.Args[1:] {
		if from, ok := strings.CutPrefix(a, core.UpdatedFromFlag); ok {
			core.App.AppendLog(fmt.Sprintf("[self-update] updated from %s to %s", from, core.Version))
			core.Notify("app_updated", "Updated to "+core.Version,
				fmt.Sprintf("Xhin GoAmpp updated itself from %s to %s.\n\nRelease notes: %s", from, core.Version, core.AppReleasesPage()))
		}
	}

	// The window needs OpenGL 2.1; a VM without 3D acceleration has none.
	// Find out before the GUI starts, and offer the software renderer.
	gl := glcheck.Prepare(exeDir)
	core.App.AppendLog(gl.String())
	if gl.Known && !gl.OK {
		if !core.HasTrayFlag() && glcheck.Offer(exeDir, gl, core.App.AppendLog) {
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
	text, _ := windows.UTF16PtrFromString(msg)
	title, _ := windows.UTF16PtrFromString("Xhin GoAmpp — fatal error")
	_, _ = windows.MessageBox(0, text, title, windows.MB_ICONERROR|windows.MB_OK)
	os.Exit(1)
}
