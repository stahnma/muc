package inventory

import (
	"reflect"
	"testing"
)

func TestParseRPM(t *testing.T) {
	out := "cronie-anacron\t(none)\t1.5.7\t13.el9\tx86_64\tcronie-1.5.7-13.el9.src.rpm\n" +
		"glibc\t(none)\t2.34\t100.el9\ti686\tglibc-2.34-100.el9.src.rpm\n" +
		"glibc\t(none)\t2.34\t100.el9\tx86_64\tglibc-2.34-100.el9.src.rpm\n" +
		"openssl-libs\t1\t3.0.7\t27.el9\tx86_64\topenssl-3.0.7-27.el9.src.rpm\n" +
		"localbuild\t(none)\t1.0\t1\tnoarch\t(none)\n" +
		"gpg-pubkey\t(none)\t8483c65d\t5ccc5b19\t(none)\t(none)\n" +
		"\n"

	got, err := parseRPM([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []Package{
		{Name: "cronie-anacron", Epoch: "0", Version: "1.5.7", Release: "13.el9", Arch: "x86_64", Source: "cronie"},
		{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "i686", Source: "glibc"},
		{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "x86_64", Source: "glibc"},
		{Name: "openssl-libs", Epoch: "1", Version: "3.0.7", Release: "27.el9", Arch: "x86_64", Source: "openssl"},
		// No source rpm recorded: fall back to the package's own name, as
		// dpkg does, so a source search still finds it.
		{Name: "localbuild", Epoch: "0", Version: "1.0", Release: "1", Arch: "noarch", Source: "localbuild"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseRPM:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseRPMRejectsShortLines(t *testing.T) {
	if _, err := parseRPM([]byte("bash\t(none)\t5.1\n")); err == nil {
		t.Fatal("want an error for a line with too few fields")
	}
}

func TestSourceFromSRPM(t *testing.T) {
	cases := map[string]string{
		"cronie-1.5.7-13.el9.src.rpm":          "cronie",
		"python-rpm-macros-3.9-52.el9.src.rpm": "python-rpm-macros",
		"kernel-5.14.0-427.el9.nosrc.rpm":      "kernel",
		"(none)":                               "",
		"":                                     "",
	}
	for in, want := range cases {
		if got := sourceFromSRPM(in); got != want {
			t.Errorf("sourceFromSRPM(%q) = %q, want %q", in, got, want)
		}
	}
}
