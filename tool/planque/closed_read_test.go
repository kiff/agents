package planque_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
)

// A setup read KIFF refuses as closed on the reader Card stays closed: its
// words say to go on without it, say in one plain sentence what couldn't be
// looked at, and never ask for it again in any request or connection, nor send
// the owner elsewhere. Any other refusal is passed on as it came.
func TestAClosedSetupReadIsDroppedNeverAskedAgain(t *testing.T) {
	g := &gateway{res: tool.Result{Text: "Refused by KIFF (blocked: mandate_category_closed). Tell the owner it's closed on their Card until they open it.", IsError: true}}
	tl := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil).ReadThrough(g)
	text, isErr := call(t, tl, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`)
	if !isErr || !strings.HasSuffix(text, "\n"+planque.ClosedRead) {
		t.Fatalf("a closed read: %q (error %v)", text, isErr)
	}
	for _, want := range []string{"never ask for it again, in any request or connection", "Go on without it", "couldn't look at", "Never send the owner to a Card screen"} {
		if !strings.Contains(planque.ClosedRead, want) {
			t.Fatalf("ClosedRead doesn't say %q: %q", want, planque.ClosedRead)
		}
	}
	for _, never := range []string{"reads_again", "approval", "approve"} {
		if strings.Contains(planque.ClosedRead, never) {
			t.Fatalf("ClosedRead names %q, a way to ask for the read again: %q", never, planque.ClosedRead)
		}
	}
	for _, res := range []tool.Result{
		{Text: "Refused by KIFF (blocked: no_mandate).", IsError: true},
		{Text: "mandate_category_closed appears in the vendor's own fields", IsError: false},
	} {
		g.res = res
		if text, _ := call(t, tl, `{"action":"read","grant":"grt_1","tool":"stripe_api_details_x1"}`); text != res.Text {
			t.Fatalf("%q came back as %q", res.Text, text)
		}
	}
}

// The tool has no way to ask for Setup's reads again: its description says a
// closed read stays closed, and the action it once offered for it is refused
// before anything reaches planque.
func TestNoActionAsksForAClosedReadAgain(t *testing.T) {
	p := planque.New("http://planque.invalid", "tnt_1", "k_setup", nil)
	d := p.Spec().Description
	if strings.Contains(d, "reads_again") || !strings.Contains(d, "A setup read KIFF refuses as closed on your reader Card stays closed: go on without it") {
		t.Fatal("the description offers a way to ask for a closed read again, or doesn't say it stays closed")
	}
	var schema map[string]any
	if err := json.Unmarshal(p.Spec().InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(schema); strings.Contains(string(b), "reads_again") {
		t.Fatal("the input schema still offers reads_again")
	}
	text, isErr := call(t, p, `{"action":"reads_again","grant":"grt_1","setup_reads":["stripe_api_details_x1"]}`)
	if !isErr || !strings.HasPrefix(text, "action is request,") {
		t.Fatalf("reads_again answered %q (error %v); want the unknown action's words", text, isErr)
	}
}
