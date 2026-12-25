// Package inventory lists the system packages installed on this host, so the
// server can answer "which hosts have package X, at which versions?".
//
// It covers rpm and dpkg only. brew, Nix and container images are left for
// later: they are not the system's own packages, and each needs its own idea
// of what a version is.
package inventory

// Package is one installed package, N-E-V-R.A plus the source package it was
// built from. Epoch is always set ("0" when the package has none) so two
// records compare field by field. Release is empty for a dpkg version with no
// Debian revision. Its JSON must stay in step with the server's
// models.InventoryPackage.
type Package struct {
	Name    string `json:"name"`
	Epoch   string `json:"epoch"`
	Version string `json:"version"`
	Release string `json:"release,omitempty"`
	Arch    string `json:"arch"`
	Source  string `json:"source,omitempty"`
}
