//go:build windows

package core

import (
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Windows' list of installed programs (appwiz.cpl, Settings → Apps) shows
// the version the installer wrote. A self-update only replaces the exe, so
// at every start Xhin GoAmpp writes its own version there. The installer
// lets users change that one key (see installer/xhingoampp.iss), because
// Xhin GoAmpp runs without administrator rights.

// uninstallKey must match AppId in installer/xhingoampp.iss.
const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\{5C4CFAD2-04E7-4C51-B90B-2A5F321D91DA}_is1`

// SyncInstalledVersion updates the program list when it shows another
// version than the one running from the installed folder.
func SyncInstalledVersion(exeDir string) {
	ver := strings.TrimPrefix(Version, "v")
	parts, ok := parseSemver(ver)
	if !ok {
		return // development build
	}
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		k, err := registry.OpenKey(root, uninstallKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if err != nil {
			continue
		}
		loc, _, _ := k.GetStringValue("InstallLocation")
		shown, _, _ := k.GetStringValue("DisplayVersion")
		k.Close()
		if !samePath(loc, exeDir) {
			continue // another installation; this is a portable copy
		}
		if shown == ver {
			return
		}
		w, err := registry.OpenKey(root, uninstallKey, registry.SET_VALUE|registry.WOW64_64KEY)
		if err != nil {
			if errors.Is(err, registry.ErrNotExist) {
				return
			}
			App.AppendLog("program list still shows " + shown + ": install " + Version +
				" once with the setup so later self-updates can correct it (" + err.Error() + ")")
			return
		}
		_ = w.SetStringValue("DisplayVersion", ver)
		_ = w.SetStringValue("DisplayName", "Xhin GoAmpp "+ver)
		_ = w.SetDWordValue("VersionMajor", uint32(parts[0]))
		_ = w.SetDWordValue("VersionMinor", uint32(parts[1]))
		w.Close()
		App.AppendLog("program list updated: " + shown + " → " + ver)
		return
	}
}

func samePath(a, b string) bool {
	clean := func(p string) string {
		return strings.ToLower(strings.TrimRight(filepath.Clean(strings.Trim(p, `"`)), `\`))
	}
	return a != "" && clean(a) == clean(b)
}
