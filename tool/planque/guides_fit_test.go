package planque_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/tool/planque"
)

// A guide is about 12 KB as planque serves it, so three of them fill what the engine keeps of an answer, and it cuts the
// end. Somebody setting a taf up then read three guides and none of the tools the search had found. The tools come
// whole, each guide comes whole or is named with how to ask for it, and the answer is never cut.
func TestASearchNeverLosesTheToolsItFound(t *testing.T) {
	for _, c := range []struct{ tools, guide, carried int }{
		{20, 12 << 10, 2}, // guides as long as they are today
		{30, 12 << 10, 1},
		{60, 31 << 10, 0}, // a guide with no room for it
		{5, 1 << 10, 3},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/accounts/tnt_1/catalog/tools" {
				var tools []map[string]any
				for i := range c.tools {
					tools = append(tools, map[string]any{"entry": fmt.Sprintf("app-%d", i%3), "slug": fmt.Sprintf("TOOL_%02d", i), "description": strings.Repeat("d", 200)})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"tools": tools})
				return
			}
			app := strings.Split(r.URL.Path, "/")[5]
			_ = json.NewEncoder(w).Encode(map[string]string{"app": app, "guide": "# " + app + "\n" + strings.Repeat("g", c.guide)})
		}))
		text, isErr := call(t, planque.New(srv.URL, "tnt_1", "k_setup", nil), `{"action":"search","q":"take a deposit"}`)
		srv.Close()
		var got struct {
			Tools  []any           `json:"tools"`
			Guides []planque.Guide `json:"guides"`
			Left   string          `json:"guides_left"`
			Which  string          `json:"which_app"`
		}
		if isErr || json.Unmarshal([]byte(text), &got) != nil || len(text) > agent.DefaultMaxToolResult {
			t.Fatalf("%+v: %d bytes, or not whole", c, len(text))
		}
		if len(got.Tools) != c.tools || got.Which == "" || len(got.Guides) != c.carried {
			t.Errorf("%+v: %d tools, %d guides", c, len(got.Tools), len(got.Guides))
		}
		for i := range 3 {
			entry := fmt.Sprintf("app-%d", i)
			if carried := i < len(got.Guides); carried == strings.Contains(got.Left, entry) {
				t.Errorf("%+v: %s carried %v, and left says %q", c, entry, carried, got.Left)
			}
		}
	}
}
