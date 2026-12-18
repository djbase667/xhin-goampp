//go:build windows

package glcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		v    string
		want bool
	}{
		{"1.1.0", false},
		{"2.0", false},
		{"2.1", true},
		{"2.1.0 - Build 10.18", true},
		{"4.6.0 NVIDIA 551.23", true},
		{"4.5 (Compatibility Profile) Mesa 26.2.4", true},
		{"", false},
		{"garbage", false},
	}
	for _, c := range cases {
		if got := versionAtLeast(c.v, 2, 1); got != c.want {
			t.Errorf("versionAtLeast(%q) = %v, want %v", c.v, got, c.want)
		}
	}
}

// The probe must run on any Windows machine; GitHub's runners have no GPU,
// so there it usually reports Windows' own OpenGL 1.1.
func TestProbeRuns(t *testing.T) {
	r := Probe()
	t.Logf("probe: %s (version %q, renderer %q)", r, r.Version, r.Renderer)
	if !r.Known {
		t.Fatalf("probe could not run: %s", r.Err)
	}
}

// With XHIN_MESA_ZIP naming the release bundle, the renderer is installed
// next to the test binary and must then provide OpenGL 2.1 or newer. It has
// to run in a process of its own, before opengl32.dll was loaded.
func TestProbeWithMesa(t *testing.T) {
	zipPath := os.Getenv("XHIN_MESA_ZIP")
	if zipPath == "" {
		t.Skip("set XHIN_MESA_ZIP to the Mesa bundle to test it")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exeDir := filepath.Dir(exe)
	if err := installMesaFromZip(zipPath, exeDir); err != nil {
		t.Fatal(err)
	}
	if !MesaInstalled(exeDir) {
		t.Fatal("opengl32.dll not installed")
	}
	r := Prepare(exeDir)
	t.Logf("probe with Mesa: %s", r)
	if !r.OK || !r.Mesa {
		t.Fatalf("Mesa did not provide OpenGL 2.1: %s", r)
	}
	if !strings.Contains(strings.ToLower(r.Renderer), "llvmpipe") {
		t.Errorf("renderer = %q, want llvmpipe", r.Renderer)
	}
}
