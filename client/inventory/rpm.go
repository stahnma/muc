package inventory

import (
	"fmt"
	"strings"
)

// rpmQueryFormat asks for one tab-separated line per package; rpm expands the
// \t and \n escapes itself. %{EPOCH} rather than %{EPOCHNUM}, which older rpm
// releases (EL7) do not know; "(none)" is mapped to "0" below.
const rpmQueryFormat = `%{NAME}\t%{EPOCH}\t%{VERSION}\t%{RELEASE}\t%{ARCH}\t%{SOURCERPM}\n`

func parseRPM(out []byte) ([]Package, error) {
	var pkgs []Package
	for i, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			return nil, fmt.Errorf("rpm output line %d has %d fields, want 6: %q", i+1, len(f), line)
		}
		// gpg-pubkey "packages" are imported signing keys, not software.
		if f[0] == "gpg-pubkey" {
			continue
		}
		epoch := f[1]
		if epoch == "(none)" || epoch == "" {
			epoch = "0"
		}
		// A package built outside rpmbuild's usual path may record no source
		// rpm. Fall back to its own name, as dpkg does, so a search by source
		// still finds it.
		source := sourceFromSRPM(f[5])
		if source == "" {
			source = f[0]
		}
		pkgs = append(pkgs, Package{
			Name: f[0], Epoch: epoch, Version: f[2], Release: f[3], Arch: f[4], Source: source,
		})
	}
	return pkgs, nil
}

// sourceFromSRPM turns "cronie-1.5.7-13.el9.src.rpm" into "cronie": strip the
// suffix, then the version and release, which never contain a dash.
func sourceFromSRPM(srpm string) string {
	s, ok := strings.CutSuffix(srpm, ".src.rpm")
	if !ok {
		if s, ok = strings.CutSuffix(srpm, ".nosrc.rpm"); !ok {
			return ""
		}
	}
	for range 2 {
		i := strings.LastIndexByte(s, '-')
		if i <= 0 {
			return ""
		}
		s = s[:i]
	}
	return s
}
