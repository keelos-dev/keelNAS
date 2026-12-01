package nas

import (
	"strings"
	"testing"
)

// The multichannel line (docs/04 section 5): a pattern, never a fixed NIC name or speed.
func TestSmbConfigInterfaces(t *testing.T) {
	c := SmbConfig(&State{}, nil, nil)
	if !strings.Contains(c, "\n  interfaces = \"vtnet*;capability=RSS\" \"iavf*;capability=RSS\"\n") {
		t.Fatalf("no interfaces line:\n%s", c)
	}
	_, g, _ := strings.Cut(c, "[global]\n")
	g, _, _ = strings.Cut(g, "\n[")
	if strings.Count(g, "interfaces =") != 1 || strings.Contains(g, "speed=") {
		t.Fatalf("global section:\n%s", g)
	}
}
