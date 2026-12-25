package inventory

import (
	"reflect"
	"testing"
)

func TestParseDpkg(t *testing.T) {
	out := "ii \tanacron\t2.3-36\tamd64\t\n" +
		"ii \tlibssl3\t3.0.11-1~deb12u2\tamd64\topenssl\n" +
		"ii \tlibc6\t2.36-9+deb12u4\ti386\tglibc\n" +
		"ii \tbsdutils\t1:2.38.1-5+deb12u1\tamd64\tutil-linux (2.38.1-5+deb12u1)\n" +
		"ii \ttzdata\t2024a\tall\t\n" +
		"hi \theldback\t2.0-1\tamd64\t\n" +
		"ri \tgoingaway\t3.0-1\tamd64\t\n" +
		"rc \toldthing\t1.0-1\tamd64\t\n" +
		"iU \thalfway\t1.0-1\tamd64\t\n"

	got, err := parseDpkg([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []Package{
		{Name: "anacron", Epoch: "0", Version: "2.3", Release: "36", Arch: "amd64", Source: "anacron"},
		{Name: "libssl3", Epoch: "0", Version: "3.0.11", Release: "1~deb12u2", Arch: "amd64", Source: "openssl"},
		{Name: "libc6", Epoch: "0", Version: "2.36", Release: "9+deb12u4", Arch: "i386", Source: "glibc"},
		{Name: "bsdutils", Epoch: "1", Version: "2.38.1", Release: "5+deb12u1", Arch: "amd64", Source: "util-linux"},
		{Name: "tzdata", Epoch: "0", Version: "2024a", Release: "", Arch: "all", Source: "tzdata"},
		// Held, and marked for removal but not yet removed: both are on disk,
		// and a CVE search that left them out would clear the very hosts
		// that pinned the vulnerable version.
		{Name: "heldback", Epoch: "0", Version: "2.0", Release: "1", Arch: "amd64", Source: "heldback"},
		{Name: "goingaway", Epoch: "0", Version: "3.0", Release: "1", Arch: "amd64", Source: "goingaway"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseDpkg:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseDpkgRejectsShortLines(t *testing.T) {
	if _, err := parseDpkg([]byte("ii \tbash\t5.2-1\n")); err == nil {
		t.Fatal("want an error for a line with too few fields")
	}
}

func TestSplitDebianVersion(t *testing.T) {
	cases := []struct{ in, e, v, r string }{
		{"2.3-36", "0", "2.3", "36"},
		{"1:2.38.1-5+deb12u1", "1", "2.38.1", "5+deb12u1"},
		{"2024a", "0", "2024a", ""},
		{"1.2-3-4", "0", "1.2-3", "4"}, // upstream may contain dashes; revision may not
		{"2:1.0", "2", "1.0", ""},
	}
	for _, c := range cases {
		e, v, r := splitDebianVersion(c.in)
		if e != c.e || v != c.v || r != c.r {
			t.Errorf("splitDebianVersion(%q) = %q %q %q, want %q %q %q", c.in, e, v, r, c.e, c.v, c.r)
		}
	}
}
