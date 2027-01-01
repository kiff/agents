package planque_test

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/planque"
)

// A refusal of the tool's own, made before planque is asked, names for the log alone where in the tool it was made, so one
// that keeps coming in a chat is found without that chat's words being read: each of these names a line of planque.go that
// makes a refusal, two different refusals name two different lines, and planque's own answer names none (it's planque's,
// with its code).
func TestTheToolsOwnRefusalsNameWhereTheyWereMadeForTheLog(t *testing.T) {
	src, err := os.ReadFile("planque.go")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(src), "\n")
	srv, seen := fake(t, false)
	tl := planque.New(srv.URL, "tnt_1", "k_setup", nil)
	place := regexp.MustCompile(`^planque\.go:(\d+)$`)
	where := map[string]string{}
	for _, in := range []string{
		`{"action":"request","server":"https://x","api":{"url":"https://y"},"name":"r","tools":[{"tool":"x","title":"X"}]}`,
		`{"action":"search"}`,
		`{"action":"nope"}`,
	} {
		r, err := tl.Call(context.Background(), json.RawMessage(in))
		if err != nil || !r.IsError {
			t.Fatalf("%s: %+v %v", in, r, err)
		}
		if len(r.Refused) != 1 {
			t.Fatalf("%s: refused %v, want one place", in, r.Refused)
		}
		m := place.FindStringSubmatch(r.Refused[0])
		if m == nil {
			t.Fatalf("%s: %q is no place in planque.go", in, r.Refused[0])
		}
		n, _ := strconv.Atoi(m[1])
		if n < 1 || n > len(lines) || !strings.Contains(lines[n-1], "return own(") {
			t.Fatalf("%s: line %d isn't a refusal: %q", in, n, lines[max(n-1, 0)])
		}
		if strings.Contains(r.Refused[0], "https") || strings.Contains(r.Refused[0], r.Text) {
			t.Fatalf("%s: the place carries the call: %q", in, r.Refused[0])
		}
		where[r.Refused[0]] = in
	}
	if len(where) != 3 {
		t.Fatalf("three refusals named %d places: %v", len(where), where)
	}
	if len(*seen) != 0 {
		t.Fatalf("a refusal of the tool's own reached planque: %v", *seen)
	}
	// planque's own answer is planque's: it keeps its code, and names no place of the tool's.
	r, err := tl.Call(context.Background(), json.RawMessage(`{"action":"request","server":"https://mcp.stripe.com","agent":"a","tools":[{"tool":"x","title":"Do x"}]}`))
	if err != nil || !r.IsError || len(r.Refused) != 0 {
		t.Fatalf("planque's answer: %+v %v", r, err)
	}
}
