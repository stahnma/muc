package models

// Inventory is one host's installed system packages, as its client last
// published them. It is stored apart from System: System is rewritten and
// pushed to every browser on every check-in, and this is a few hundred KB
// that changes a few times a week. Its JSON must stay in step with the
// client's inventory.Inventory.
type Inventory struct {
	Hostname    string             `json:"hostname"`
	Manager     string             `json:"manager"`
	CollectedAt string             `json:"collected_at"`
	Hash        string             `json:"hash"`
	Packages    []InventoryPackage `json:"packages"`
}

// InventoryPackage is one installed package, N-E-V-R.A plus its source
// package. Epoch is "0" when the package has none.
type InventoryPackage struct {
	Name    string `json:"name"`
	Epoch   string `json:"epoch"`
	Version string `json:"version"`
	Release string `json:"release,omitempty"`
	Arch    string `json:"arch"`
	Source  string `json:"source,omitempty"`
}

// EVR is epoch:version-release, the form search results show. The epoch is
// always written so two versions that differ only in it do not look alike.
func (p InventoryPackage) EVR() string {
	e := p.Epoch
	if e == "" {
		e = "0"
	}
	if p.Release == "" {
		return e + ":" + p.Version
	}
	return e + ":" + p.Version + "-" + p.Release
}

// Inventory statuses a client reports in its check-in.
const (
	InventoryStatusOK          = "ok"
	InventoryStatusUnsupported = "unsupported"
	InventoryStatusFailed      = "failed"
)
