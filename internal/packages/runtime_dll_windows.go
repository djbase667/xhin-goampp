//go:build windows

package packages

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dllFileVersion returns a DLL's file version packed as major<<48 | minor<<32 |
// build<<16 | revision, so versions compare as plain integers. It returns 0
// when the file is missing or carries no version resource.
func dllFileVersion(path string) uint64 {
	var zero windows.Handle
	size, err := windows.GetFileVersionInfoSize(path, &zero)
	if err != nil || size == 0 {
		return 0
	}
	buf := make([]byte, size)
	if err := windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])); err != nil {
		return 0
	}
	var info *windows.VS_FIXEDFILEINFO
	var infoLen uint32
	if err := windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\`, unsafe.Pointer(&info), &infoLen); err != nil || info == nil {
		return 0
	}
	return uint64(info.FileVersionMS)<<32 | uint64(info.FileVersionLS)
}

// newestRuntimeDLL picks between the VC++ runtime DLL bundled in runtime\ and
// the one installed in System32, returning whichever has the higher file
// version. The bundled copy wins ties and unknowns, as it did before.
func newestRuntimeDLL(bundled, name string) string {
	sysDir, err := windows.GetSystemDirectory()
	if err != nil {
		return bundled
	}
	system := filepath.Join(sysDir, name)
	if dllFileVersion(system) > dllFileVersion(bundled) {
		return system
	}
	return bundled
}
