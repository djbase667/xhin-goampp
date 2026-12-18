//go:build windows

// Package glcheck makes sure the GUI can draw. Xhin GoAmpp's window needs
// OpenGL 2.1. A virtual machine without 3D acceleration (Hyper-V's default
// "Microsoft Hyper-V Video" adapter, VMware or VirtualBox without 3D) and
// some remote sessions only offer Windows' built-in OpenGL 1.1, so the window
// cannot be created while the tray icon still works. Probe finds that out
// before the GUI starts, and Fix puts Mesa's software renderer (llvmpipe)
// next to xhingoampp.exe, which Windows then loads instead.
package glcheck

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// MesaDLLs are the files of the software renderer, in the order they are
// checked. libglapi.dll only exists in older Mesa releases.
var MesaDLLs = []string{"opengl32.dll", "libgallium_wgl.dll", "libglapi.dll"}

// Result describes the OpenGL the GUI will get.
type Result struct {
	OK       bool   // OpenGL 2.1 or newer is available
	Known    bool   // false when the probe itself could not run
	Version  string // GL_VERSION, e.g. "1.1.0" or "4.5 (Compatibility Profile) Mesa 26.2.4"
	Renderer string // GL_RENDERER, e.g. "GDI Generic" or "llvmpipe (LLVM 19.1.7, 256 bits)"
	Mesa     bool   // Mesa's opengl32.dll sits next to the exe
	Err      string
}

func (r Result) String() string {
	switch {
	case !r.Known:
		return "OpenGL check skipped: " + r.Err
	case r.OK:
		return fmt.Sprintf("OpenGL %s on %s", r.Version, r.Renderer)
	case r.Err != "":
		return "no usable OpenGL: " + r.Err
	default:
		return fmt.Sprintf("OpenGL %s on %s is too old (2.1 needed)", r.Version, r.Renderer)
	}
}

// MesaInstalled reports whether Mesa's opengl32.dll is next to the exe.
func MesaInstalled(exeDir string) bool {
	_, err := os.Stat(filepath.Join(exeDir, "opengl32.dll"))
	return err == nil
}

// Prepare selects Mesa's CPU renderer when Mesa is present (its MSVC build
// could otherwise pick a D3D12 path that a VM cannot run), then probes.
func Prepare(exeDir string) Result {
	mesa := MesaInstalled(exeDir)
	if mesa && os.Getenv("GALLIUM_DRIVER") == "" {
		_ = os.Setenv("GALLIUM_DRIVER", "llvmpipe")
	}
	r := Probe()
	r.Mesa = mesa
	return r
}

const (
	glVersion  = 0x1F02
	glRenderer = 0x1F01

	pfdDrawToWindow  = 0x00000004
	pfdSupportOpenGL = 0x00000020
	pfdDoubleBuffer  = 0x00000001
)

type pixelFormatDescriptor struct {
	nSize           uint16
	nVersion        uint16
	dwFlags         uint32
	iPixelType      uint8
	cColorBits      uint8
	cRedBits        uint8
	cRedShift       uint8
	cGreenBits      uint8
	cGreenShift     uint8
	cBlueBits       uint8
	cBlueShift      uint8
	cAlphaBits      uint8
	cAlphaShift     uint8
	cAccumBits      uint8
	cAccumRedBits   uint8
	cAccumGreenBits uint8
	cAccumBlueBits  uint8
	cAccumAlphaBits uint8
	cDepthBits      uint8
	cStencilBits    uint8
	cAuxBuffers     uint8
	iLayerType      uint8
	bReserved       uint8
	dwLayerMask     uint32
	dwVisibleMask   uint32
	dwDamageMask    uint32
}

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")
	// Not a system DLL on purpose: like GLFW, load opengl32.dll through the
	// normal search order so a Mesa copy next to the exe is the one probed.
	opengl32 = windows.NewLazyDLL("opengl32.dll")

	procCreateWindowExW   = user32.NewProc("CreateWindowExW")
	procDestroyWindow     = user32.NewProc("DestroyWindow")
	procGetDC             = user32.NewProc("GetDC")
	procReleaseDC         = user32.NewProc("ReleaseDC")
	procChoosePixelFormat = gdi32.NewProc("ChoosePixelFormat")
	procSetPixelFormat    = gdi32.NewProc("SetPixelFormat")
	procWglCreateContext  = opengl32.NewProc("wglCreateContext")
	procWglMakeCurrent    = opengl32.NewProc("wglMakeCurrent")
	procWglDeleteContext  = opengl32.NewProc("wglDeleteContext")
	procGlGetString       = opengl32.NewProc("glGetString")
)

// Probe creates a hidden window with an OpenGL context and reads the
// version, just as the GUI will do.
func Probe() (r Result) {
	defer func() {
		if p := recover(); p != nil {
			r = Result{Err: fmt.Sprint("probe failed: ", p)}
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := opengl32.Load(); err != nil {
		return Result{Known: true, Err: "opengl32.dll cannot be loaded: " + err.Error()}
	}
	class, _ := windows.UTF16PtrFromString("STATIC")
	title, _ := windows.UTF16PtrFromString("xhin-gl-probe")
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 16, 16, 0, 0, 0, 0)
	if hwnd == 0 {
		return Result{Err: "no probe window: " + err.Error()}
	}
	defer procDestroyWindow.Call(hwnd)
	hdc, _, _ := procGetDC.Call(hwnd)
	if hdc == 0 {
		return Result{Err: "no device context"}
	}
	defer procReleaseDC.Call(hwnd, hdc)

	pfd := pixelFormatDescriptor{
		nVersion:     1,
		dwFlags:      pfdDrawToWindow | pfdSupportOpenGL | pfdDoubleBuffer,
		cColorBits:   32,
		cDepthBits:   24,
		cStencilBits: 8,
	}
	pfd.nSize = uint16(unsafe.Sizeof(pfd))
	format, _, _ := procChoosePixelFormat.Call(hdc, uintptr(unsafe.Pointer(&pfd)))
	if format == 0 {
		return Result{Known: true, Err: "no OpenGL pixel format"}
	}
	if ok, _, _ := procSetPixelFormat.Call(hdc, format, uintptr(unsafe.Pointer(&pfd))); ok == 0 {
		return Result{Known: true, Err: "OpenGL pixel format refused"}
	}
	ctx, _, _ := procWglCreateContext.Call(hdc)
	if ctx == 0 {
		return Result{Known: true, Err: "no OpenGL context"}
	}
	defer procWglDeleteContext.Call(ctx)
	if ok, _, _ := procWglMakeCurrent.Call(hdc, ctx); ok == 0 {
		return Result{Known: true, Err: "OpenGL context cannot be used"}
	}
	defer procWglMakeCurrent.Call(0, 0)

	r = Result{Known: true, Version: glString(glVersion), Renderer: glString(glRenderer)}
	r.OK = versionAtLeast(r.Version, 2, 1)
	return r
}

func glString(name uintptr) string {
	p, _, _ := procGlGetString.Call(name)
	if p == 0 {
		return ""
	}
	// p points into the driver's memory, not Go's; read it through a
	// pointer to the uintptr so vet's unsafeptr check is satisfied.
	return windows.BytePtrToString(*(**byte)(unsafe.Pointer(&p)))
}

// versionAtLeast parses the leading "major.minor" of a GL_VERSION string.
func versionAtLeast(v string, major, minor int) bool {
	field := strings.Fields(v)
	if len(field) == 0 {
		return false
	}
	parts := strings.SplitN(field[0], ".", 3)
	if len(parts) < 2 {
		return false
	}
	ma, err1 := strconv.Atoi(parts[0])
	mi, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return false
	}
	return ma > major || (ma == major && mi >= minor)
}
