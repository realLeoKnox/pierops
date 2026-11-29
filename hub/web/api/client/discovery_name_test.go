package client

import (
	"strings"
	"testing"
)

func TestDiscoveryNameBoundaries(t *testing.T) {
	for _, name := range []string{"正常节点", "host.example.invalid", "", strings.Repeat("a", 128)} {
		if !validDiscoveryName(name) {
			t.Fatal("valid name rejected")
		}
	}
	for _, name := range []string{strings.Repeat("a", 129), "bad\x00name", "bad\nname", "<img>", string([]byte{255})} {
		if validDiscoveryName(name) {
			t.Fatal("unsafe discovery name accepted")
		}
	}
}
