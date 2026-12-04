//go:build windows

package packages

import "testing"

func TestVariantLabelRoundTrip(t *testing.T) {
	const name = "test-variant-label"
	DownloadCatalog[name] = DownloadSpec{Variants: []VariantSpec{
		{Version: "8.6", Label: "8.6 NTS"},
		{Version: "22"},
	}}
	defer delete(DownloadCatalog, name)

	if got := VariantLabel(name, "8.6"); got != "8.6 NTS" {
		t.Fatalf("VariantLabel(8.6) = %q, want %q", got, "8.6 NTS")
	}
	if got := VariantFromLabel(name, "8.6 NTS"); got != "8.6" {
		t.Fatalf("VariantFromLabel(8.6 NTS) = %q, want %q", got, "8.6")
	}
	// Branches without a label show and map back as themselves.
	if got := VariantLabel(name, "22"); got != "22" {
		t.Fatalf("VariantLabel(22) = %q, want %q", got, "22")
	}
	if got := VariantFromLabel(name, "22"); got != "22" {
		t.Fatalf("VariantFromLabel(22) = %q, want %q", got, "22")
	}
}
