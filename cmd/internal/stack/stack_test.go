package stack

import (
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

// Production reads as before; a test run starts only on the test stack's
// hosts, each named, none of them production's; any other stack is refused.
func TestARunStartsOnlyOnTheStackItNames(t *testing.T) {
	test := map[string]string{
		"E2E_STACK":      "test",
		"E2E_PLANQUE":    "https://planque.test.example",
		"E2E_TAFS_CLOUD": "https://cloud.test.example",
		"E2E_VENDOR":     "https://fakes.test.example/mcp",
		"E2E_SAY_SHOPS":  "https://one.test.example/mcp https://two.test.example/mcp",
	}
	if err := Check(envOf(test)); err != nil {
		t.Fatalf("the test stack: %v", err)
	}
	for _, s := range []string{"", "production"} {
		if err := Check(envOf(map[string]string{"E2E_STACK": s})); err != nil {
			t.Errorf("production (%q): %v", s, err)
		}
	}
	for name, spoil := range map[string]func(m map[string]string){
		"no planque":                  func(m map[string]string) { delete(m, "E2E_PLANQUE") },
		"no tafs cloud":               func(m map[string]string) { m["E2E_TAFS_CLOUD"] = "" },
		"production's planque":        func(m map[string]string) { m["E2E_PLANQUE"] = Planque },
		"production's tafs cloud":     func(m map[string]string) { m["E2E_TAFS_CLOUD"] = "https://CLOUD.tafs.kiff.dev:443/" },
		"production's, fully written": func(m map[string]string) { m["E2E_PLANQUE"] = "https://planque.kiff.dev./" },
		"the vendor on production":    func(m map[string]string) { m["E2E_VENDOR"] = "https://planque.kiff.dev/fake/mcp" },
		"one shop on production":      func(m map[string]string) { m["E2E_SAY_SHOPS"] += " https://planque.kiff.dev/fake/mcp" },
		"the pay shop on production":  func(m map[string]string) { m["E2E_SAY_PAY_SHOP"] = "https://shop.planque.kiff.dev" },
		"a shop that isn't one":       func(m map[string]string) { m["E2E_SAY_SHOPS"] = "one.test.example" },
		"no planque but a space":      func(m map[string]string) { m["E2E_PLANQUE"] = " " },
		"a host that isn't one":       func(m map[string]string) { m["E2E_PLANQUE"] = "planque.test.example" },
		"another stack":               func(m map[string]string) { m["E2E_STACK"] = "staging" },
	} {
		m := map[string]string{}
		for k, v := range test {
			m[k] = v
		}
		spoil(m)
		err := Check(envOf(m))
		if err == nil {
			t.Errorf("%s: started", name)
			continue
		}
		// The setting is named, never its value.
		if strings.Contains(err.Error(), "example") || strings.Contains(err.Error(), "kiff.dev") {
			t.Errorf("%s: the error shows a value: %v", name, err)
		}
	}
}

func TestOnProduction(t *testing.T) {
	for addr, want := range map[string]bool{
		"https://planque.kiff.dev":       true,
		"https://planque.kiff.dev./v1":   true,
		"https://eu.planque.kiff.dev":    true,
		"https://cloud.tafs.kiff.dev":    true,
		"https://planque-test.kiff.dev":  false,
		"https://planque.kiff.dev.other": false,
		"planque.kiff.dev":               false,
		"":                               false,
	} {
		if got := OnProduction(addr); got != want {
			t.Errorf("OnProduction(%q) = %v, want %v", addr, got, want)
		}
	}
}

// A KIFF of the test stack's own is taken on the test stack alone, as https and its host, never under production's domain or
// as an IP literal; unset, a run reaches production's KIFF as before.
func TestATestStacksOwnKIFFIsItsAloneAndNeverProductions(t *testing.T) {
	test := map[string]string{"E2E_STACK": "test", "E2E_PLANQUE": "https://planque.test.example", "E2E_TAFS_CLOUD": "https://cloud.test.example"}
	with := func(kv ...string) func(string) string {
		m := map[string]string{}
		for k, v := range test {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	own := []string{"E2E_KIFF_API", "https://api.kiff.test.example/", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"}
	if err := Check(with(own...)); err != nil {
		t.Fatalf("the test stack's own KIFF: %v", err)
	}
	if got := KIFFAPI(with("E2E_KIFF_API", "https://API.kiff.test.example/")); got != "https://api.kiff.test.example" {
		t.Fatalf("its address: %q", got)
	}
	if got := KIFFAPI(with("E2E_KIFF_API", "https://api.kiff.test.example:8443")); got != "https://api.kiff.test.example:8443" {
		t.Fatalf("its address with a port: %q", got)
	}
	if got := KIFFGateway(with(own...)); got != "https://gw.kiff.test.example/mcp" {
		t.Fatalf("its gateway: %q", got)
	}
	// Production's KIFF: its own address, and no gateway of the test stack's, even where the judge's is set.
	if got, gw := KIFFAPI(with()), KIFFGateway(with("E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp")); got != KIFF || gw != "" {
		t.Fatalf("unset: %q %q", got, gw)
	}
	for name, env := range map[string]func(string) string{
		"its own API with no gateway": with("E2E_KIFF_API", "https://api.kiff.test.example"),
		"a gateway that isn't https":  with("E2E_KIFF_API", "https://api.kiff.test.example", "E2E_KIFF_GATEWAY", "http://gw.kiff.test.example/mcp"),
		"production's API":            with("E2E_KIFF_API", "https://api.kiff.dev", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"production's gateway as API": with("E2E_KIFF_API", "https://mcp.kiff.dev", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"production's gateway beside": with("E2E_KIFF_API", "https://api.kiff.test.example", "E2E_KIFF_GATEWAY", "https://mcp.kiff.dev"),
		"another name under kiff.dev": with("E2E_KIFF_API", "https://api.test.kiff.dev", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"an IP literal":               with("E2E_KIFF_API", "https://203.0.113.7", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"not https":                   with("E2E_KIFF_API", "http://api.kiff.test.example", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"a path after it":             with("E2E_KIFF_API", "https://api.kiff.test.example/v1", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"a query after it":            with("E2E_KIFF_API", "https://api.kiff.test.example?x", "E2E_KIFF_GATEWAY", "https://gw.kiff.test.example/mcp"),
		"on production's stack":       func(k string) string { return map[string]string{"E2E_KIFF_API": "https://api.kiff.test.example"}[k] },
	} {
		if err := Check(env); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}
