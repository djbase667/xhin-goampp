//go:build windows

package glcheck

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows"

	"goampp/internal/packages"
)

// MesaURL is the software renderer bundle that every Xhin GoAmpp release
// carries (built by the release workflow from pal1000/mesa-dist-win).
const MesaURL = "https://github.com/djbase667/xhin-goampp/releases/latest/download/xhingoampp-mesa-x64.zip"

const mesaManualHelp = "To set it up by hand: download the \"release-msvc\" .7z from\r\n" +
	"https://github.com/pal1000/mesa-dist-win/releases, open its x64 folder and copy\r\n" +
	"opengl32.dll and libgallium_wgl.dll (and libglapi.dll if present) next to\r\n" +
	"xhingoampp.exe. Then start Xhin GoAmpp again."

// InstallMesa downloads the renderer bundle and puts its DLLs next to the
// exe. It installs nothing unless opengl32.dll is in the bundle.
func InstallMesa(exeDir string, log func(string)) error {
	dlDir := filepath.Join(exeDir, "downloads")
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		return err
	}
	zipPath := filepath.Join(dlDir, "xhingoampp-mesa-x64.zip")
	_ = os.Remove(zipPath)
	if err := packages.HttpDownload(MesaURL, zipPath, log, nil); err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if err := installMesaFromZip(zipPath, exeDir); err != nil {
		return err
	}
	log(fmt.Sprintf("OpenGL: installed the Mesa software renderer next to %s", filepath.Join(exeDir, "xhingoampp.exe")))
	return nil
}

// installMesaFromZip puts the bundle's DLLs (and its readme and licence)
// next to the exe. Mesa may need the VC++ runtime, which is not on every
// Windows install, so the copy Xhin GoAmpp ships in runtime\ is put beside
// it too when the folder has none.
func installMesaFromZip(zipPath, exeDir string) error {
	staging := filepath.Join(exeDir, "downloads", "mesa-x64")
	_ = os.RemoveAll(staging)
	defer os.RemoveAll(staging)
	if err := packages.ExtractZipMatching(zipPath, staging, "", func(rel string) bool {
		return slices.Contains(MesaDLLs, strings.ToLower(filepath.Base(rel))) ||
			strings.HasPrefix(strings.ToLower(filepath.Base(rel)), "mesa-")
	}); err != nil {
		return fmt.Errorf("unpack: %w", err)
	}
	found := map[string]string{}
	_ = filepath.WalkDir(staging, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found[strings.ToLower(d.Name())] = p
		}
		return nil
	})
	if found["opengl32.dll"] == "" {
		return errors.New("the download does not contain opengl32.dll")
	}
	for name, src := range found {
		if err := packages.CopyFile(src, filepath.Join(exeDir, name)); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
	}
	for _, dll := range []string{"vcruntime140.dll", "vcruntime140_1.dll", "msvcp140.dll"} {
		src := filepath.Join(exeDir, "runtime", dll)
		dst := filepath.Join(exeDir, dll)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if _, err := os.Stat(src); err == nil {
			_ = packages.CopyFile(src, dst)
		}
	}
	return nil
}

// Offer explains the problem and, when the user agrees, installs Mesa. It
// reports true when Mesa was installed and the app should restart.
func Offer(exeDir string, r Result, log func(string)) bool {
	if r.Mesa {
		// Mesa is already there and still does not work: nothing to install.
		msgBox("Xhin GoAmpp cannot open its window.\r\n\r\n"+
			"Even with the Mesa software renderer next to xhingoampp.exe, "+r.String()+".\r\n\r\n"+
			"Xhin GoAmpp keeps running in the tray, but its window cannot be shown.\r\n\r\n"+mesaManualHelp,
			windows.MB_ICONWARNING|windows.MB_OK)
		return false
	}
	answer := msgBox("Xhin GoAmpp cannot open its window on this computer: "+r.String()+".\r\n\r\n"+
		"This happens in virtual machines without 3D acceleration (such as Hyper-V's "+
		"\"Microsoft Hyper-V Video\" adapter) and in some remote sessions. The tray icon "+
		"works, but the window cannot be drawn.\r\n\r\n"+
		"Set up the Mesa software renderer now? About 25 MB is downloaded from "+
		"github.com/djbase667/xhin-goampp and placed next to xhingoampp.exe, for this "+
		"program only. Xhin GoAmpp then restarts.\r\n\r\n"+
		"Yes = set up and restart     No = continue without a window",
		windows.MB_ICONWARNING|windows.MB_YESNO)
	if answer != idYes {
		log("OpenGL: software renderer declined; the window will not open")
		return false
	}
	if err := InstallMesa(exeDir, log); err != nil {
		log("OpenGL: setting up the software renderer failed: " + err.Error())
		msgBox("Setting up the software renderer failed:\r\n"+err.Error()+"\r\n\r\n"+mesaManualHelp,
			windows.MB_ICONERROR|windows.MB_OK)
		return false
	}
	return true
}

// Restart starts xhingoampp.exe again without --tray, so the new process
// opens its window, and returns once it is started.
func Restart() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"--restarted"}
	for _, a := range os.Args[1:] {
		if a != "--tray" && a != "--restarted" {
			args = append(args, a)
		}
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	return cmd.Start()
}

const idYes = 6 // IDYES, the Yes button of a MessageBox

func msgBox(text string, flags uint32) int32 {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString("Xhin GoAmpp — display")
	r, _ := windows.MessageBox(0, t, c, flags|windows.MB_SETFOREGROUND)
	return r
}
