// Package stack is which kiff stack a run reads and grades: production, or
// the test stack, with its own tafs cloud, agents and planque in an AWS
// account of its own. KIFF is production's for both, the test stack on its
// test tenant alone, until the test stack names a KIFF of its own
// (E2E_KIFF_API, and its gateway E2E_KIFF_GATEWAY).
package stack

import (
	"fmt"
	"net"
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

// KIFF is production's KIFF API: what a run reaches when it names none.
const KIFF = "https://api.kiff.dev"

// productionDomain is the domain of production's own hosts: the test stack's KIFF has a name of its own, never one under
// it, as the test stack's guard has it for every host it reaches.
const productionDomain = "kiff.dev"

// KIFFAPI is the KIFF API a run reaches: the test stack's own, E2E_KIFF_API, as https and its host (and port) alone, or
// production's. Check has refused any other.
func KIFFAPI(env func(string) string) string {
	if a := strings.TrimSpace(env("E2E_KIFF_API")); a != "" {
		if u, err := url.Parse(a); err == nil {
			return "https://" + strings.ToLower(u.Host)
		}
	}
	return KIFF
}

// KIFFGateway is the gateway of the test stack's own KIFF, E2E_KIFF_GATEWAY, which Check asks for with E2E_KIFF_API; ""
// when a run reaches production's KIFF, whose gateway its caller knows.
func KIFFGateway(env func(string) string) string {
	if strings.TrimSpace(env("E2E_KIFF_API")) == "" {
		return ""
	}
	return strings.TrimSpace(env("E2E_KIFF_GATEWAY"))
}

// plainHTTPS says addr is https and a host, with nothing after it but one slash.
func plainHTTPS(addr string) bool {
	u, err := url.Parse(strings.TrimSpace(addr))
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && (u.Path == "" || u.Path == "/") &&
		!strings.ContainsAny(addr, "?#")
}

// onKIFF says addr can't be the test stack's own KIFF: a host under production's domain, or an IP literal, which says no
// name at all.
func onKIFF(addr string) bool {
	h := hostOf(addr)
	return h == productionDomain || strings.HasSuffix(h, "."+productionDomain) || net.ParseIP(h) != nil
}

// Check says whether a run may start on the stack it names (E2E_STACK): none,
// or "production", reads production as before. "test" starts only when every
// host it reads is the test stack's: E2E_PLANQUE and E2E_TAFS_CLOUD set, and
// none of them, nor a stand-in's (the fake vendor's, E2E_VENDOR; the shops', E2E_SAY_SHOPS and E2E_SAY_PAY_SHOP), on a
// production host: a run hands a stand-in its own word. Anything else is refused. It says which setting is wrong, never its value.
//
// A KIFF of the test stack's own, E2E_KIFF_API, is taken on the test stack alone, as https and its host, never under
// production's domain or as an IP literal; with it, its gateway (E2E_KIFF_GATEWAY) is set too, every call to a gateway
// goes there, and it's https and never production's either. Unset, a run reaches production's KIFF, as before.
func Check(env func(string) string) error {
	api := strings.TrimSpace(env("E2E_KIFF_API"))
	switch s := env("E2E_STACK"); s {
	case "", "production":
		if api != "" {
			return fmt.Errorf("E2E_KIFF_API names a KIFF of the test stack's own: a run on production reads production's")
		}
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
	if api != "" {
		if !plainHTTPS(api) {
			return fmt.Errorf("a test run's E2E_KIFF_API is https:// and a host, nothing after it")
		}
		if onKIFF(api) {
			return fmt.Errorf("a test run's E2E_KIFF_API is under production's domain, or no name")
		}
		gw := strings.TrimSpace(env("E2E_KIFF_GATEWAY"))
		if u, err := url.Parse(gw); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("a test run with a KIFF of its own needs E2E_KIFF_GATEWAY, an https address: otherwise its calls would go to production's gateway")
		}
		if onKIFF(gw) {
			return fmt.Errorf("a test run's E2E_KIFF_GATEWAY is under production's domain, or no name, with a KIFF of the test stack's own")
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
