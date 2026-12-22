package main

import (
	"strings"
)

// builtAsk is the built set an approval hands the owner's app to sign (kiff/tafs approval.ts, the built_cards step):
// KIFF's draft route and the body tafs cloud built from the agreed rules, which the app sends as given.
type builtAsk struct {
	Method string
	Path   string
	Body   map[string]any
}

// builtFrom is the built set a check answered, or nil: a built step (built_cards, or a combined step carrying the
// built set in place of Coach's draft) with KIFF's draft request. Its preview isn't taken: the harness asks KIFF's own.
func builtFrom(body map[string]any) *builtAsk {
	step, _ := body["step"].(string)
	req, _ := body["request"].(map[string]any)
	if req == nil || !strings.HasPrefix(step, "built_") && step != "tools_and_cards" && step != "key_and_cards" {
		return nil
	}
	ask := builtAsk{}
	ask.Method, _ = req["method"].(string)
	ask.Path, _ = req["path"].(string)
	ask.Body, _ = req["body"].(map[string]any)
	return &ask
}
