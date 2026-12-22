package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
	"github.com/kiff/agents/tool"
)

func plCall(t *testing.T, id, name, input string) session.Event {
	t.Helper()
	b, err := json.Marshal(agent.ToolCallBody{CallID: id, Tool: name, Input: json.RawMessage(input)})
	if err != nil {
		t.Fatal(err)
	}
	return session.Event{Kind: session.ToolCall, Body: b}
}

func plResult(t *testing.T, id, name, text string, isErr bool) session.Event {
	t.Helper()
	b, err := json.Marshal(agent.ToolResultBody{CallID: id, Tool: name, Result: tool.Result{Text: text, IsError: isErr}})
	if err != nil {
		t.Fatal(err)
	}
	return session.Event{Kind: session.ToolResult, Body: b}
}

// A transcript says which of planque's answers showed Coach a name before it
// asked for it: describe's listing by name, the request's tools in full however
// long its api, and every refusal by the action it refused. Before, a describe
// call and its answer left no line, and a key request was cut inside its api,
// before its tools (Eval 48337502286).
func TestATranscriptPlacesEachNameSetupAskedPlanqueFor(t *testing.T) {
	long := strings.Repeat("x", 300)
	api := `{"url":"https://vendor.example/` + long + `/openapi.json","base":"https://vendor.example/sheets/v1","auth":{"in":"header","name":"X-Sheets-Key"}}`
	events := []session.Event{
		plCall(t, "c1", "planque", `{"action":"describe","api":`+api+`}`),
		plResult(t, "c1", "planque", `{"title":"Sheets","total":2,"held":"2 operations planque holds on this server aren't listed: a request can't name them",`+
			`"operations":[{"name":"getSheet","title":"A sheet","read_only":true,"arguments":[{"name":"sheet","in":"path"}]},{"name":"listRows","read_only":true,"arguments":[]}]}`, false),
		plCall(t, "c2", "planque", `{"action":"request","name":"Intros","taf_name":"Intros","api":`+api+`,"tools":[{"tool":"listRows","title":"Read rows"},{"tool":"updateRow","title":"Mark a row"}]}`),
		plResult(t, "c2", "planque", "planque answered 400: updateRow has no reviewed row on this server", true),
		plCall(t, "c3", "planque", `{"action":"request","api":`+api+`,"tools":[{"tool":"listRows","title":"Read rows"}]}`),
		plResult(t, "c3", "planque", `{"id":"grt_1","state":"pending"}`, false),
		plCall(t, "c4", "kiff", `{"action":"draft"}`),
		plResult(t, "c4", "kiff", `{"ok":true}`, false),
		plCall(t, "c5", "drafts", `{"action":"submit"}`),
		plResult(t, "c5", "drafts", "the draft names a tool the grant doesn't hold", true),
	}
	actions := map[string]string{}
	var lines []string
	for _, e := range events {
		lines = append(lines, planqueLines(e, actions)...)
	}
	all := strings.Join(lines, "\n")
	want := []string{
		"setup → planque describe: ",
		"planque describe listed 2: getSheet, listRows; total 2; held: 2 operations planque holds",
		"setup → planque request tools: " + `[{"tool":"listRows","title":"Read rows"},{"tool":"updateRow","title":"Mark a row"}]`,
		"planque refused request: planque answered 400: updateRow has no reviewed row",
		"setup → planque request tools: " + `[{"tool":"listRows","title":"Read rows"}]`,
		// Another tool's refusal, as the transcript always kept it.
		"drafts refused: the draft names a tool the grant doesn't hold",
	}
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("no line with %q in:\n%s", w, all)
		}
	}
	// Eight lines: describe's call and answer, two lines for each request, planque's refusal and the other
	// tool's. A request that went through, and another tool's call or its answer that went through, leave none.
	if len(lines) != 8 {
		t.Fatalf("%d lines:\n%s", len(lines), all)
	}
	// describe's answer is kept by name only: never an operation's title or arguments.
	if strings.Contains(all, `"in":"path"`) || strings.Contains(all, "A sheet") {
		t.Fatalf("describe's details kept:\n%s", all)
	}
	if strings.Contains(all, "kiff") || strings.Contains(all, "submit") {
		t.Fatalf("another tool's call, or its answer that went through, kept:\n%s", all)
	}
}

// An answer to a call the transcript didn't see is read as no action's: a
// refusal still says so, and a listing that isn't one says that, never a guess.
func TestATranscriptReadsAnAnswerWithoutItsCall(t *testing.T) {
	actions := map[string]string{}
	if got := planqueLines(plResult(t, "x", "planque", "nope", true), actions); len(got) != 1 || got[0] != "planque refused a call: nope" {
		t.Fatalf("%q", got)
	}
	if got := planqueLines(plResult(t, "x", "planque", `{"operations":[]}`, false), actions); len(got) != 0 {
		t.Fatalf("an answer read as describe's without its call: %q", got)
	}
	actions["d"] = "describe"
	if got := planqueLines(plResult(t, "d", "planque", "not json", false), actions); len(got) != 1 || !strings.Contains(got[0], "isn't its listing") {
		t.Fatalf("%q", got)
	}
}

// A report places the draft an approval used: each kiff_draft call is kept
// with its Cards' granted actions and whether lines came with them, and its
// answer, accepted or refused (Eval 50071374481: an accepted draft without
// lines left no line, so the approval's draft had to be inferred).
func TestATranscriptKeepsEachDraftAndWhetherItCarriedLines(t *testing.T) {
	actions := map[string]string{}
	withLines := `{"action":"submit","agent_id":"agt_x","label":"Refunds","cards":[{"id":"c1","grants":[{"action":"create_refund"},{"action":"get_charge"}],"aggregates":[{"limit":5000}]}],"lines":[{"group":"asks","category":"money","words":"Refunds over €5 ask you."},{"group":"cant","category":"unclear","words":"Nothing else."}]}`
	without := `{"action":"submit","agent_id":"agt_x","label":"Refunds","cards":[{"id":"c1","grants":[{"action":"create_refund_04f0"}]}]}`
	var got []string
	for _, e := range []session.Event{
		plCall(t, "a", "kiff_draft", without),
		plResult(t, "a", "kiff_draft", "KIFF answered 400: not declared", true),
		plCall(t, "b", "kiff_draft", withLines),
		plResult(t, "b", "kiff_draft", `{"draft":"drf_secret"}`, false),
	} {
		got = append(got, planqueLines(e, actions)...)
	}
	want := []string{
		"setup → kiff_draft submit: 1 card(s) [create_refund_04f0]; no lines",
		"kiff_draft refused: KIFF answered 400: not declared",
		"setup → kiff_draft submit: 1 card(s) [create_refund, get_charge]; 2 lines",
		"kiff_draft accepted",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, l := range got {
		if strings.Contains(l, "drf_") || strings.Contains(l, "€5") || strings.Contains(l, "5000") {
			t.Errorf("a line carries a draft id, the lines' words or a limit: %s", l)
		}
	}
}

// A drafted pay grant's purchase rule reaches the report whole, with its
// delivery address only as the names of the fields it sets: never a value.
func TestDraftPurchaseLinesKeepTheRuleNotTheAddress(t *testing.T) {
	in := json.RawMessage(`{"action":"submit","cards":[{"grants":[{"action":"browse_open"}]},{"grants":[{"action":"browse_pay","purchase":{"mode":"ask_each_time","per_purchase":3000,"deliver_to":{"line1":"1 Rue Secret","city":"Paris","postal_code":"75001","name":"A Person","line2":""},"buyer":{"name":"B Buyer","email":"b@example.test","phone":"+33100000000"},"deliver_also":[{"line1":"2 Rue Other","city":"Lyon"}],"invoice":{"name":"Firm SA","vat":"FR00123","address":"3 Rue Bill"},"nickname":"Office"}}]}]}`)
	lines := draftPurchaseLines(in)
	if len(lines) != 1 {
		t.Fatalf("one line for the one grant with a purchase, got %q", lines)
	}
	l := lines[0]
	for _, want := range []string{"card 1 browse_pay purchase:", `"mode":"ask_each_time"`, `"per_purchase":3000`, `"deliver_to":{"set":["city","line1","name","postal_code"]}`} {
		if !strings.Contains(l, want) {
			t.Fatalf("the line must carry %q: %s", want, l)
		}
	}
	for _, want := range []string{`"buyer":{"set":["email","name","phone"]}`, `"deliver_also":[{"set":["city","line1"]}]`, `"invoice":{"set":["address","name","vat"]}`, `"nickname":"set"`} {
		if !strings.Contains(l, want) {
			t.Fatalf("every personal field is its set fields' names only (%q): %s", want, l)
		}
	}
	for _, never := range []string{"Rue Secret", "Paris", "75001", "A Person", "B Buyer", "example.test", "+331", "Rue Other", "Lyon", "Firm SA", "FR00123", "Rue Bill", "Office"} {
		if strings.Contains(l, never) {
			t.Fatalf("an address value reached the report (%q): %s", never, l)
		}
	}
	if got := draftPurchaseLines(json.RawMessage(`{"cards":[{"grants":[{"action":"read"}]}]}`)); len(got) != 0 {
		t.Fatalf("no purchase, no line: %q", got)
	}
}

// planqueLines keeps the purchase line after the draft's own line.
func TestPlanqueLinesCarryTheDraftsPurchase(t *testing.T) {
	body, _ := json.Marshal(map[string]any{"tool": "kiff_draft", "call_id": "c1", "input": json.RawMessage(`{"action":"submit","cards":[{"grants":[{"action":"pay","purchase":{"mode":"ask_each_time"}}]}]}`)})
	got := planqueLines(session.Event{Kind: session.ToolCall, Body: body}, map[string]string{})
	if len(got) != 2 || !strings.Contains(got[1], "card 0 pay purchase:") {
		t.Fatalf("the draft line, then its purchase line: %q", got)
	}
}

// Each fill KIFF skipped on a draft's Cards is a line of its own, with its condition, read from the call's recorded
// result (never its text), so a run's report counts a missing one per charge instead of reading KIFF's log. A Card id is
// the model's: a newline in it stays on its own line. Past maxSkipLines the rest are one count; none, or a record of
// another shape, is "accepted".
func TestATranscriptCountsEachFillKIFFSkipped(t *testing.T) {
	got := draftLines(json.RawMessage(`[{"card":"refunds-x-create_refund-refused","fill":"one_per_object","condition":"no_lookup"},` +
		`{"card":"refunds-x\nowner: yes → taf: refunds","fill":"one_per_object","condition":"two_objects"}]`))
	want := []string{"kiff_draft accepted",
		"KIFF skipped a fill: one_per_object on refunds-x-create_refund-refused (no_lookup)",
		"KIFF skipped a fill: one_per_object on refunds-x owner: yes → taf: refunds (two_objects)"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	many := make([]map[string]string, maxSkipLines+3)
	for i := range many {
		many[i] = map[string]string{"card": "c", "fill": "one_per_object", "condition": "no_lookup"}
	}
	raw, _ := json.Marshal(many)
	if got := draftLines(raw); len(got) != maxSkipLines+2 || got[len(got)-1] != "KIFF skipped 3 more fills" {
		t.Errorf("past the cap: %d lines, last %q", len(got), got[len(got)-1])
	}
	for _, raw := range []string{"", "null", `{"card":"c"}`, `[{"card":1}]`} {
		if got := draftLines(json.RawMessage(raw)); len(got) != 1 || got[0] != "kiff_draft accepted" {
			t.Errorf("%q: %q", raw, got)
		}
	}
}
