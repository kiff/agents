package planque_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// Invariant: the address that a person called their own goes to planque beside the tools, on both ways a taf's tools are set, and a
// request that names none sends none
// Category: truth
// Attack: the address is dropped on the way of a sign-in used again, so their next taf asks for it once more
// Refused: planque hears it on each, and only where it was said
func TestTheAddressCalledTheirsGoesWithTheTools(t *testing.T) {
	const mail = `"tools":[{"tool":"outlook_send_email","title":"Send","fixed_arguments":{"to":"ana@home.example"}}]`
	for name, c := range map[string]struct{ in, want string }{
		"tools":           {`{"action":"tools","grant":"grt_1",` + mail + `,"theirs":"ana@home.example"}`, `"ana@home.example"`},
		"a sign-in again": {`{"action":"request","reuse":"grt_9","agent":"mail-k7q3x9xz",` + mail + `,"theirs":"ana@home.example"}`, `"ana@home.example"`},
		"not said":        {`{"action":"tools","grant":"grt_1",` + mail + `}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var set map[string]json.RawMessage
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/tools") {
					_ = json.NewDecoder(r.Body).Decode(&set)
				}
				_, _ = w.Write([]byte(`{"id":"grt_9","status":"listed","entry":"connector:composio:outlook"}`))
			}))
			defer srv.Close()
			if res, err := planque.New(srv.URL, "tnt_1", "k_setup", nil).Call(inChat("mail it to ana@home.example", ""), json.RawMessage(c.in)); err != nil || res.IsError {
				t.Fatalf("%v %+v", err, res)
			}
			if got := string(set["theirs"]); got != c.want {
				t.Errorf("theirs is %q, want %q", got, c.want)
			}
			if got := string(set["person_wrote"]); got != `["ana@home.example"]` {
				t.Errorf("person_wrote is %s", got)
			}
		})
	}
}

// Invariant: a person who says that an address isn't theirs has it forgotten on that connection, and nothing else of it ends
// Category: bypass
// Attack: the request that ends what waits is sent in its place, or one with no connection named
// Refused: only the address's own route is called, and with no connection none is
func TestForgetEndsTheAddressAlone(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	if res, err := tl.Call(t.Context(), json.RawMessage(`{"action":"forget"}`)); err != nil || !res.IsError {
		t.Errorf("no connection named: %v %+v", err, res)
	}
	res, err := tl.Call(t.Context(), json.RawMessage(`{"action":"forget","grant":"grt_5"}`))
	if err != nil || res.IsError || !strings.Contains(res.Text, "forgotten") {
		t.Errorf("forget: %v %+v", err, res)
	}
	if len(seen) != 1 || seen[0] != "DELETE /v1/accounts/tnt_1/grants/grt_5/receives-at" {
		t.Errorf("planque got %q", seen)
	}
}
