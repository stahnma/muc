package inventory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Statuses reported in the check-in's inventory_status.
const (
	StatusOK          = "ok"
	StatusUnsupported = "unsupported"
	StatusFailed      = "failed"
)

// queryTimeout bounds one rpm/dpkg query. A full listing takes about a second;
// a minute means the database is locked or the host is in trouble.
const queryTimeout = time.Minute

// Env is how Collect reaches the host, so tests can fake it.
type Env struct {
	Exists func(path string) bool
	Run    func(name string, args ...string) ([]byte, error)
}

// HostEnv is the real host.
func HostEnv() Env {
	return Env{
		Exists: func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		},
		Run: func(name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			// The timeout kills rpm, but a child it left holding stdout
			// would keep Output waiting regardless; this bounds that too.
			cmd.WaitDelay = 5 * time.Second
			out, err := cmd.Output()
			// "exit status 1" alone tells the operator nothing; rpm and
			// dpkg-query say what went wrong on stderr.
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				if msg := strings.TrimSpace(string(exitErr.Stderr)); msg != "" {
					err = fmt.Errorf("%w: %s", err, msg)
				}
			}
			return out, err
		},
	}
}

// Result is one collection attempt. Packages is nil unless Status is ok: a
// partial list would answer "is X installed?" with a false no.
type Result struct {
	Status   string
	Manager  string
	Packages []Package
	Err      string
}

// Collect lists the packages of the host's own package manager. The choice
// mirrors how the updates package detects managers. apt is checked first
// because a Debian host may have rpm installed with an empty database, and
// rpm counts only alongside dnf, yum or zypper for the same reason the other
// way round.
func Collect(env Env) Result {
	switch {
	case env.Exists("/usr/bin/apt") && env.Exists("/usr/bin/dpkg-query"):
		return run(env, "dpkg", parseDpkg, "/usr/bin/dpkg-query", "-W", "-f="+dpkgQueryFormat)
	case env.Exists("/usr/bin/rpm") &&
		(env.Exists("/usr/bin/dnf") || env.Exists("/usr/bin/yum") || env.Exists("/usr/bin/zypper")):
		return run(env, "rpm", parseRPM, "/usr/bin/rpm", "-qa", "--qf", rpmQueryFormat)
	default:
		return Result{Status: StatusUnsupported, Err: "no rpm or dpkg package manager on this host"}
	}
}

func run(env Env, manager string, parse func([]byte) ([]Package, error), name string, args ...string) Result {
	out, err := env.Run(name, args...)
	if err != nil {
		return Result{Status: StatusFailed, Manager: manager, Err: fmt.Sprintf("%s: %v", name, err)}
	}
	pkgs, err := parse(out)
	if err != nil {
		return Result{Status: StatusFailed, Manager: manager, Err: err.Error()}
	}
	// Every real host has at least the package manager itself installed, so
	// an empty list is a broken query, not an empty host.
	if len(pkgs) == 0 {
		return Result{Status: StatusFailed, Manager: manager, Err: name + " listed no packages"}
	}
	return Result{Status: StatusOK, Manager: manager, Packages: pkgs}
}
