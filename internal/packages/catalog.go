//go:build windows

// Package packages is the download engine: the service catalogue that
// internal/services fills, latest-version resolvers, URL fallbacks, the
// download cache, extraction and installed-package metadata.
package packages

// FileKind selects how a downloaded artifact is installed. These were bare
// strings compared in a switch, so a typo in the catalogue fell through to the
// "unknown kind" arm at install time rather than failing to compile.
type FileKind string

const (
	Zip  FileKind = "zip"  // archive — extracted, with StripTop stripped off
	Exe  FileKind = "exe"  // silent installer — run with /S /D=<dir>
	File FileKind = "file" // one file — copied to TargetFile
)

type DownloadSpec struct {
	Version    string
	URL        string
	FileName   string
	InstallDir string

	StripTop string

	Kind FileKind

	TargetFile string

	CheckFile string

	PostInstall func(installDir string, log func(string)) error

	Notes string

	Variants []VariantSpec

	URLResolver func(log func(string)) (url, fileName, stripTop, version string, err error)
}

type VariantSpec struct {
	Version  string
	URL      string
	FileName string
	StripTop string

	// Label is what the GUI shows for this branch (e.g. "8.6 NTS"). Version
	// stays the key used in config.json and by the latest-version resolvers.
	Label string

	Notes string
}

// VariantLabel returns the display label for a branch of a service, falling
// back to the branch key itself.
func VariantLabel(name, version string) string {
	if spec, ok := DownloadCatalog[name]; ok {
		for _, v := range spec.Variants {
			if v.Version == version && v.Label != "" {
				return v.Label
			}
		}
	}
	return version
}

// VariantFromLabel maps a display label back to its branch key.
func VariantFromLabel(name, label string) string {
	if spec, ok := DownloadCatalog[name]; ok {
		for _, v := range spec.Variants {
			if v.Label == label && v.Label != "" {
				return v.Version
			}
		}
	}
	return label
}

var DownloadCatalog = map[string]DownloadSpec{}

// Register adds a service's download recipe to the catalogue. Each service
// package calls it from init. resolver, when non-nil, finds the newest build
// at install time; the spec's own URL stays as the offline fallback.
func Register(name string, spec DownloadSpec, resolver LatestResolver) {
	DownloadCatalog[name] = spec
	if resolver != nil {
		registerLatestResolver(name, resolver)
	}
}
