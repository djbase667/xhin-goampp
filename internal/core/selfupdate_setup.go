//go:build windows

package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"goampp/internal/packages"
)

// An installation made with the setup is updated with the setup of the new
// version, run with administrator rights after Windows' UAC prompt. Setup
// then also updates the version in the list of installed programs, which
// Xhin GoAmpp itself may not change. Portable copies keep using the exe
// swap in selfupdate.go.

// InstalledWithSetup reports whether appDir is the folder the setup
// installed (its uninstall key points there).
func InstalledWithSetup(appDir string) bool {
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		k, err := registry.OpenKey(root, uninstallKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		loc, _, _ := k.GetStringValue("InstallLocation")
		k.Close()
		if samePath(loc, appDir) {
			return true
		}
	}
	return false
}

// AppUpdateUsesSetup tells the page whether Update now will show a UAC prompt.
func AppUpdateUsesSetup(rel AppRelease) bool {
	exe, err := os.Executable()
	return err == nil && rel.SetupURL != "" && InstalledWithSetup(filepath.Dir(exe))
}

// errUACDeclined means the user answered No to the UAC prompt.
var errUACDeclined = errors.New("the administrator confirmation (UAC) was declined; nothing was changed")

// setupArgs are the setup's command line: silent, into the same folder,
// and start Xhin GoAmpp again afterwards (see installer/xhingoampp.iss).
func setupArgs(appDir, from string) string {
	return fmt.Sprintf(`/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /DIR="%s" /RELAUNCH=1 /FROM=%s`,
		strings.TrimRight(appDir, `\`), from)
}

func applyViaSetup(rel AppRelease, appDir string, log func(string)) error {
	dlDir := filepath.Join(appDir, "downloads")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return err
	}
	setup := filepath.Join(dlDir, rel.SetupName)
	log(fmt.Sprintf("downloading the setup of Xhin GoAmpp %s", rel.Tag))
	if err := packages.HttpDownload(rel.SetupURL, setup, log, nil); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if err := verifyDigest(setup, rel.SetupDigest); err != nil {
		os.Remove(setup)
		return err
	}
	if rel.SetupDigest != "" {
		log("download verified (SHA-256)")
	}

	// Stop the services first, so this process can quit at once when the
	// setup starts; start them again when the prompt is declined.
	var running []*ManagedService
	for _, ms := range App.Services {
		if ms.Service != nil && ms.Service.Running() {
			running = append(running, ms)
		}
	}
	SetStatus("Stopping services for the update...")
	StopAllServices()

	log("asking Windows for administrator confirmation (UAC)")
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(setup)
	args, _ := windows.UTF16PtrFromString(setupArgs(appDir, Version))
	dir, _ := windows.UTF16PtrFromString(dlDir)
	err := windows.ShellExecute(0, verb, file, args, dir, windows.SW_HIDE)
	if err != nil {
		for _, ms := range running {
			StartService(ms)
		}
		UiRefreshServices()
		if errors.Is(err, windows.Errno(1223)) { // ERROR_CANCELLED: No at the UAC prompt
			log("UAC declined; services started again")
			return errUACDeclined
		}
		return fmt.Errorf("starting the setup: %w", err)
	}
	log(fmt.Sprintf("setup of %s started; Xhin GoAmpp quits and the setup starts it again", rel.Tag))
	SetRestarting()
	UiQuit()
	return nil
}
