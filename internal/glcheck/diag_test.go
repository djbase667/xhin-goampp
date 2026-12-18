//go:build windows

package glcheck

import (
	"os"
	"path/filepath"
	"testing"
)

// Diagnostic only: probe Mesa with whatever GALLIUM_DRIVER the environment
// has (or none), without Prepare forcing llvmpipe.
func TestDiagMesaDriver(t *testing.T) {
	zipPath := os.Getenv("XHIN_MESA_ZIP")
	if zipPath == "" {
		t.Skip("no zip")
	}
	exe, _ := os.Executable()
	if err := installMesaFromZip(zipPath, filepath.Dir(exe)); err != nil {
		t.Fatal(err)
	}
	t.Logf("GALLIUM_DRIVER=%q", os.Getenv("GALLIUM_DRIVER"))
	r := Probe()
	t.Logf("result: %s | version %q | renderer %q", r, r.Version, r.Renderer)
}
