package inventory

import (
	"fmt"
	"strings"
)

// dpkgQueryFormat asks for status, name, version, arch and source per line;
// dpkg-query expands the \t and \n escapes itself. ${Source} rather than
// ${source:Package}, which older dpkg releases lack; it is empty when the
// source is named like the package, and may carry a "(version)" suffix when
// the two versions differ.
const dpkgQueryFormat = `${db:Status-Abbrev}\t${Package}\t${Version}\t${Architecture}\t${Source}\n`

func parseDpkg(out []byte) ([]Package, error) {
	var pkgs []Package
	for i, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			return nil, fmt.Errorf("dpkg-query output line %d has %d fields, want 5: %q", i+1, len(f), line)
		}
		// The second status letter is the package's current state, and only
		// "i" means its files are on disk. The first is what was asked for,
		// so "hi" (held) and "ri"/"pi" (marked for removal, not yet removed)
		// are installed all the same; dropping them would clear exactly the
		// hosts that pinned a vulnerable version. "rc" is removed with config
		// left behind, and the rest are half-done states.
		if len(f[0]) < 2 || f[0][1] != 'i' {
			continue
		}
		source, _, _ := strings.Cut(strings.TrimSpace(f[4]), " ")
		if source == "" {
			source = f[1]
		}
		e, v, r := splitDebianVersion(f[2])
		pkgs = append(pkgs, Package{Name: f[1], Epoch: e, Version: v, Release: r, Arch: f[3], Source: source})
	}
	return pkgs, nil
}

// splitDebianVersion splits [epoch:]upstream[-revision]. The epoch ends at the
// first colon; the revision starts after the last dash, since upstream
// versions may contain dashes but revisions may not.
func splitDebianVersion(s string) (epoch, version, release string) {
	epoch = "0"
	if e, rest, ok := strings.Cut(s, ":"); ok {
		epoch, s = e, rest
	}
	if i := strings.LastIndexByte(s, '-'); i >= 0 {
		return epoch, s[:i], s[i+1:]
	}
	return epoch, s, ""
}
