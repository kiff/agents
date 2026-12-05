package kiff_test

import "testing"

// A call the connection refused carries the connection's own code, from its
// structured content, only where it says the connection refused it and only
// in a code's shape: a reader goes by the code, never the refusal's words.
func TestARefusedCallCarriesTheConnectionsCode(t *testing.T) {
	for name, c := range map[string]struct {
		structured map[string]any
		want       string
	}{
		"the connection's refusal":   {map[string]any{"refused_by": "connection", "code": "waits_for_approval", "sent": false}, "waits_for_approval"},
		"no refused_by":              {map[string]any{"code": "coach_request"}, ""},
		"refused by someone else":    {map[string]any{"refused_by": "vendor", "code": "coach_request"}, ""},
		"a code in the wrong shape":  {map[string]any{"refused_by": "connection", "code": "Coach Request"}, ""},
		"a code that isn't a string": {map[string]any{"refused_by": "connection", "code": 42}, ""},
	} {
		srv, _ := busyGateway(t, 1, c.structured)
		out := busyCall(t, srv, `{"url":"https://shop.example"}`)
		if !out.IsError || out.Code != c.want {
			t.Errorf("%s: %+v", name, out)
		}
	}
	// An answer that isn't an error carries no code.
	srv, _ := busyGateway(t, 0, nil)
	if out := busyCall(t, srv, `{"url":"https://shop.example"}`); out.IsError || out.Code != "" {
		t.Errorf("answered: %+v", out)
	}
}
