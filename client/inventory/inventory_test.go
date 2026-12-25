package inventory

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"testing"
)

var sample = []Package{
	{Name: "bash", Epoch: "0", Version: "5.1.8", Release: "9.el9", Arch: "x86_64", Source: "bash"},
	{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "x86_64", Source: "glibc"},
	{Name: "glibc", Epoch: "0", Version: "2.34", Release: "100.el9", Arch: "i686", Source: "glibc"},
}

func TestHashIgnoresOrder(t *testing.T) {
	reversed := []Package{sample[2], sample[1], sample[0]}
	if Hash(sample) != Hash(reversed) {
		t.Fatal("hash depends on input order")
	}
}

func TestHashChangesWithAnyField(t *testing.T) {
	changed := append([]Package(nil), sample...)
	changed[0].Release = "10.el9"
	if Hash(sample) == Hash(changed) {
		t.Fatal("hash ignored a release change")
	}
}

func TestEncodeRoundTrips(t *testing.T) {
	inv := New("web1", "rpm", sample)
	data, err := Encode(inv)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var back Inventory
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Hostname != "web1" || back.Manager != "rpm" || back.CollectedAt == "" {
		t.Fatalf("round trip lost the header: %+v", back)
	}
	if back.Hash != inv.Hash || len(back.Packages) != 3 || back.Packages[0].Name != "bash" {
		t.Fatalf("round trip lost data: %+v", back)
	}
	// New sorts, so the i686 glibc comes before x86_64.
	if back.Packages[1].Arch != "i686" {
		t.Fatalf("packages not sorted: %+v", back.Packages)
	}
}

func TestNewDoesNotReorderCallersSlice(t *testing.T) {
	in := append([]Package(nil), sample...)
	New("web1", "rpm", in)
	if in[1].Arch != "x86_64" {
		t.Fatal("New sorted the caller's slice in place")
	}
}
