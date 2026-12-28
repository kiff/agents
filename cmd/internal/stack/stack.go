// Package stack is which kiff stack a run reads and grades: production, or
// the test stack, with its own tafs cloud, agents and planque in an AWS
// account of its own. KIFF is production's for both, the test stack on its
// test tenant alone.
package stack

import (
	"fmt"
	"net/url"
	"strings"
)

// Production's planque and tafs cloud: what a run reads when it names no host.
const (
	Planque = "https://planque.kiff.dev"
	Cloud   = "https://cloud.tafs.kiff.dev"
)

// productionHosts are production's own hosts: a test run reaches none of them.
var productionHosts = []string{hostOf(Planque), hostOf(Cloud)}

// Check says whether a run may start on the stack it names (E2E_STACK): none,
// or "production", reads production as before. "test" starts only when every
// host it reads is the test stack's: E2E_PLANQUE and E2E_TAFS_CLOUD set, and
// none of them, nor a stand-in's (the fake vendor's, E2E_VENDOR; the shops', E2E_SAY_SHOPS and E2E_SAY_PAY_SHOP), on a
// production host: a run hands a stand-in its own word. Anything else is refused. It says which setting is wrong, never its value.
func Check(env func(string) string) error {
	switch s := env("E2E_STACK"); s {
	case "", "production":
		return nil
	case "test":
	default:
		return fmt.Errorf("E2E_STACK is %q: a run reads production or test", s)
	}
	for _, k := range []string{"E2E_PLANQUE", "E2E_TAFS_CLOUD"} {
		if strings.TrimSpace(env(k)) == "" {
			return fmt.Errorf("a test run needs %s: left empty it would read production's", k)
		}
	}
	for _, k := range []string{"E2E_PLANQUE", "E2E_TAFS_CLOUD", "E2E_VENDOR", "E2E_SAY_SHOPS", "E2E_SAY_PAY_SHOP"} {
		for _, v := range strings.Fields(env(k)) { // the shops are several, a space between them
			if hostOf(v) == "" {
				return fmt.Errorf("a test run's %s isn't an address", k)
			}
			if OnProduction(v) {
				return fmt.Errorf("a test run's %s is on production's host", k)
			}
		}
	}
	return nil
}

// OnProduction says whether addr is on one of production's own hosts.
func OnProduction(addr string) bool {
	h := hostOf(addr)
	for _, p := range productionHosts {
		if h != "" && (h == p || strings.HasSuffix(h, "."+p)) {
			return true
		}
	}
	return false
}

// hostOf is an address's host, lowercased, with no port and no closing dot
// (planque.kiff.dev. is planque.kiff.dev); "" when it has none.
func hostOf(addr string) string {
	u, err := url.Parse(strings.TrimSpace(addr))
	if err != nil || u.Scheme == "" {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}
