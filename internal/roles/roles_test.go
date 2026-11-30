package roles

import "testing"

// Every embedded contract parses. A contract edit that YAML reads as a map
// (an unquoted ": " in a list item) made `idea init` refuse to start
// ("roles: parse product_manager"), and nothing in `make ci` loaded them.
func TestEveryContractLoads(t *testing.T) {
	names := Names()
	if len(names) == 0 {
		t.Fatal("no role contracts embedded")
	}
	for _, n := range names {
		if _, err := Load(n); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}
