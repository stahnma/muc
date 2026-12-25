package inventory

import (
	"errors"
	"testing"
)

func fakeEnv(present ...string) Env {
	have := map[string]bool{}
	for _, p := range present {
		have[p] = true
	}
	return Env{
		Exists: func(p string) bool { return have[p] },
		Run: func(name string, args ...string) ([]byte, error) {
			switch name {
			case "/usr/bin/rpm":
				return []byte("bash\t(none)\t5.1\t1.el9\tx86_64\tbash-5.1-1.el9.src.rpm\n"), nil
			case "/usr/bin/dpkg-query":
				return []byte("ii \tbash\t5.2-1\tamd64\t\n"), nil
			}
			return nil, errors.New("unexpected command " + name)
		},
	}
}

func TestCollectPicksManager(t *testing.T) {
	cases := []struct {
		present []string
		manager string
		status  string
	}{
		{[]string{"/usr/bin/apt", "/usr/bin/dpkg-query", "/usr/bin/rpm"}, "dpkg", StatusOK},
		{[]string{"/usr/bin/dnf", "/usr/bin/rpm"}, "rpm", StatusOK},
		{[]string{"/usr/bin/yum", "/usr/bin/rpm"}, "rpm", StatusOK},
		{[]string{"/usr/bin/zypper", "/usr/bin/rpm"}, "rpm", StatusOK},
		{[]string{"/usr/bin/rpm"}, "", StatusUnsupported}, // rpm alone is not the system's manager
		{nil, "", StatusUnsupported},
	}
	for _, c := range cases {
		res := Collect(fakeEnv(c.present...))
		if res.Status != c.status || res.Manager != c.manager {
			t.Errorf("present %v: got status %q manager %q, want %q %q",
				c.present, res.Status, res.Manager, c.status, c.manager)
		}
		if c.status == StatusOK && len(res.Packages) != 1 {
			t.Errorf("present %v: got %d packages", c.present, len(res.Packages))
		}
	}
}

func TestCollectReportsFailure(t *testing.T) {
	env := fakeEnv("/usr/bin/dnf", "/usr/bin/rpm")
	env.Run = func(string, ...string) ([]byte, error) { return nil, errors.New("rpmdb locked") }
	res := Collect(env)
	if res.Status != StatusFailed || res.Err == "" || res.Packages != nil {
		t.Fatalf("got %+v, want a failure with no packages", res)
	}
}

// An empty listing from a host that has a package manager means the query
// went wrong, not that nothing is installed.
func TestCollectTreatsAnEmptyListingAsFailure(t *testing.T) {
	env := fakeEnv("/usr/bin/dnf", "/usr/bin/rpm")
	env.Run = func(string, ...string) ([]byte, error) { return nil, nil }
	if res := Collect(env); res.Status != StatusFailed || res.Packages != nil {
		t.Fatalf("got %+v, want a failure with no packages", res)
	}
}
