package models

import "testing"

func TestEVR(t *testing.T) {
	cases := []struct {
		p    InventoryPackage
		want string
	}{
		{InventoryPackage{Epoch: "0", Version: "1.5.7", Release: "13.el9"}, "0:1.5.7-13.el9"},
		{InventoryPackage{Epoch: "1", Version: "2.38.1", Release: "5+deb12u1"}, "1:2.38.1-5+deb12u1"},
		{InventoryPackage{Epoch: "0", Version: "2024a"}, "0:2024a"},
		{InventoryPackage{Version: "3"}, "0:3"},
	}
	for _, c := range cases {
		if got := c.p.EVR(); got != c.want {
			t.Errorf("EVR(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
}
