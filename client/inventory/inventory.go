// Package inventory lists the system packages installed on this host, so the
// server can answer "which hosts have package X, at which versions?".
//
// It covers rpm and dpkg only. brew, Nix and container images are left for
// later: they are not the system's own packages, and each needs its own idea
// of what a version is.
package inventory

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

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

// MaxEncodedBytes is the largest gzipped inventory the client will publish.
// The embedded NATS server allows 1 MB per message and an external one may
// allow less; staying under it means an oversized host reports an error
// instead of losing the message silently.
const MaxEncodedBytes = 900 * 1024

// Inventory is what the client publishes. Its JSON must stay in step with the
// server's models.Inventory.
type Inventory struct {
	Hostname    string    `json:"hostname"`
	Manager     string    `json:"manager"` // rpm or dpkg
	CollectedAt string    `json:"collected_at"`
	Hash        string    `json:"hash"`
	Packages    []Package `json:"packages"`
}

// New sorts pkgs (name, then arch, then the rest) and stamps the hash. It
// sorts a copy, so the caller's slice keeps its order.
func New(hostname, manager string, pkgs []Package) Inventory {
	pkgs = slices.Clone(pkgs)
	slices.SortFunc(pkgs, func(a, b Package) int { return strings.Compare(line(a), line(b)) })
	return Inventory{
		Hostname:    hostname,
		Manager:     manager,
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
		Hash:        Hash(pkgs),
		Packages:    pkgs,
	}
}

// line is the canonical form of one package for sorting and hashing. Tabs
// cannot appear in any field, since both parsers split on them.
func line(p Package) string {
	return strings.Join([]string{p.Name, p.Arch, p.Epoch, p.Version, p.Release, p.Source}, "\t")
}

// Hash identifies a package set regardless of order. The check-in carries
// it, so the server can tell whether its stored copy is current without the
// list itself travelling every five minutes.
func Hash(pkgs []Package) string {
	lines := make([]string, len(pkgs))
	for i, p := range pkgs {
		lines[i] = line(p)
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// Encode gzips the inventory's JSON, refusing anything over MaxEncodedBytes.
func Encode(inv Inventory) ([]byte, error) {
	raw, err := json.Marshal(inv)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxEncodedBytes {
		return nil, fmt.Errorf("inventory of %d packages is %d bytes compressed, over the %d-byte limit",
			len(inv.Packages), buf.Len(), MaxEncodedBytes)
	}
	return buf.Bytes(), nil
}
