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
