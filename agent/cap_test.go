package agent

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/show"
)

func TestALongToolResultIsCutAndSaysSo(t *testing.T) {
	long := strings.Repeat("é", DefaultMaxToolResult) // 2 bytes a rune: twice the cap
	got := capResult(long, DefaultMaxToolResult)
	if !utf8.ValidString(got) {
		t.Fatal("cut inside a rune")
	}
	if !strings.HasPrefix(got, long[:DefaultMaxToolResult]) || !strings.Contains(got, "cut at 32 KB of 64 KB") || !strings.Contains(got, "Call again for less") {
		t.Fatalf("got …%q", got[len(got)-200:])
	}
	if short := "ok"; capResult(short, DefaultMaxToolResult) != short {
		t.Fatal("a short result was changed")
	}
}

// What a run has read is cleared all at once, with the call after the model was
// told of it: never before, never the newest. Under the threshold nothing
// changes, so the cache holds.
func TestReadResultsAreClearedTogetherOnceTold(t *testing.T) {
	big := strings.Repeat("x", 30<<10)
	use := func(id, tool string) model.Message {
		return model.Message{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: id, Tool: tool}}}
	}
	result := func(id, text string) model.Message {
		return model.Message{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: id, Result: text}}}
	}
	msgs := []model.Message{use("a", "list_charges"), result("a", big)}
	if got := clearRead(msgs, 48<<10, nil, true); got[1].Blocks[0].Result != big || len(got[1].Blocks) != 1 {
		t.Fatal("cleared, or told, under the threshold: only 30 KB is read")
	}
	msgs = append(msgs, use("b", "list_charges"), result("b", big))
	told := clearRead(msgs, 48<<10, nil, true)
	if told[1].Blocks[0].Result != big || told[3].Blocks[0].Result != big {
		t.Fatal("cleared before the model was told")
	}
	if want := fmt.Sprintf(ClearNotice, 60); len(told[3].Blocks) != 2 || told[3].Blocks[1].Text != want {
		t.Fatalf("the model wasn't told: %d blocks", len(told[3].Blocks))
	}
	if said := told[3].Blocks[1].Text; !strings.Contains(said, "never mention it in what you tell them") {
		t.Fatalf("the clearing isn't kept from the person: %s", said)
	}
	if len(msgs[3].Blocks) != 1 {
		t.Fatal("telling changed the caller's messages")
	}
	// A turn that reads nothing more isn't told: what it read stands for its answer.
	if got := clearRead(msgs, 48<<10, nil, false); len(got[3].Blocks) != 1 || got[1].Blocks[0].Result != big {
		t.Fatal("told, or cleared, before a closing turn")
	}
	got := clearRead(append(told, use("c", "get_charge"), result("c", "ch_1")), 48<<10, nil, true)
	if want := fmt.Sprintf(ClearedNote, "list_charges", 30); got[1].Blocks[0].Result != want || got[3].Blocks[0].Result != want {
		t.Fatalf("read results = %.80q, %.80q; want both cleared", got[1].Blocks[0].Result, got[3].Blocks[0].Result)
	}
	if got[5].Blocks[0].Result != "ch_1" || len(got[5].Blocks) != 1 {
		t.Fatal("the newest result was cleared, or told of, before the model read it")
	}
	if msgs[1].Blocks[0].Result != big || told[1].Blocks[0].Result != big {
		t.Fatal("clearing changed the caller's messages")
	}
}

// A vendor's indented JSON reaches the model compacted, values untouched;
// anything that isn't wholly JSON stays as it is.
func TestJSONResultsAreCompacted(t *testing.T) {
	indented := "{\n  \"data\": [\n    {\"id\": \"ch_1\", \"description\": \"two  spaces\\n kept\"}\n  ],\n  \"has_more\": true\n}\n"
	if got, want := compactJSON(indented), `{"data":[{"id":"ch_1","description":"two  spaces\n kept"}],"has_more":true}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	for _, text := range []string{"Refunded ch_1.", "{ not json", "[1, 2] and more", "", "42"} {
		if got := compactJSON(text); got != text {
			t.Fatalf("%q changed to %q", text, got)
		}
	}
}

// The definition's bound applies after compaction; 0 is the default.
func TestTheDefinitionBoundsOneResult(t *testing.T) {
	if (Agent{}).maxToolResult() != DefaultMaxToolResult || (Agent{MaxToolResult: 4 << 10}).maxToolResult() != 4<<10 {
		t.Fatal("the bound isn't the definition's, or the default")
	}
	items := make([]string, 400)
	for i := range items {
		items[i] = fmt.Sprintf("{\n    \"id\": \"ch_%03d\",\n    \"amount\": 15000\n  }", i)
	}
	page := "{\n  \"data\": [\n  " + strings.Join(items, ",\n  ") + "\n  ]\n}"
	got := capResult(compactJSON(page), 4<<10)
	if !strings.HasPrefix(got, `{"data":[{"id":"ch_000","amount":15000},`) || !strings.Contains(got, "cut at 4 KB of") || !strings.Contains(got, "with a filter or a smaller limit") {
		t.Fatalf("got %q…", got[:120])
	}
}

// A tool's images (a drive's screenshot, kiff/tafs#544) reach the model with
// its result, and leave with its text when the run clears what was read: in
// the same clearing, so the cache breaks once.
func TestAToolsImagesComeAndGoWithItsResult(t *testing.T) {
	img := []model.Image{{MediaType: "image/jpeg", Bytes: []byte("jpeg")}}
	b := resultBlock(ToolResultBody{CallID: "c1", Tool: "app_look", Result: tool.Result{Text: "Looked", Images: img}})
	if len(b.Images) != 1 || b.Result != "Looked" {
		t.Fatalf("block = %+v", b)
	}
	big := strings.Repeat("x", 49<<10)
	msgs := []model.Message{
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "app_look"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: big, Images: img}, {Kind: model.Text, Text: fmt.Sprintf(ClearNotice, 49)}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c2", Tool: "app_look"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c2", Result: "new", Images: img}}},
	}
	got := clearRead(msgs, 48<<10, nil, true)
	if got[1].Blocks[0].Images != nil || !cleared(got[1].Blocks[0].Result) {
		t.Fatalf("a cleared result kept its images: %+v", got[1].Blocks[0])
	}
	if len(got[3].Blocks[0].Images) != 1 {
		t.Fatal("the newest result lost its image")
	}
	if len(msgs[1].Blocks[0].Images) != 1 {
		t.Fatal("clearing changed the messages it was given")
	}
}

// The owner's answer to a card is never cleared: the show tool's result is
// their decision, and nothing the agent wrote since restates it. Coach lost the
// owner's "modo: test" to a clearing, then told them they never chose it (Eval
// 42141761407). Other results the model read are cleared as before.
func TestAnOwnersAnswerIsNeverCleared(t *testing.T) {
	answer := `{"answer":{"conectar":{"value":"si"},"limite":{"value":"50"},"modo":{"value":"test"},"origen":{"value":"chat"}},"words":"modo: Prueba (recomendado para empezar)"}`
	big := strings.Repeat("x", 49<<10)
	msgs := []model.Message{
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "q1", Tool: "show"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "q1", Result: answer}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c1", Tool: "planque"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c1", Result: big}, {Kind: model.Text, Text: fmt.Sprintf(ClearNotice, 49)}}},
		{Role: model.Assistant, Blocks: []model.Block{{Kind: model.ToolUse, CallID: "c2", Tool: "planque"}}},
		{Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "c2", Result: "new"}}},
	}
	keep := func(name string) bool { return name == "show" }
	got := clearRead(msgs, 48<<10, keep, true)
	if got[1].Blocks[0].Result != answer {
		t.Fatalf("the owner's answer was cleared: %q", got[1].Blocks[0].Result)
	}
	if !cleared(got[3].Blocks[0].Result) || got[5].Blocks[0].Result != "new" {
		t.Fatalf("the other results: %q, %q", got[3].Blocks[0].Result, got[5].Blocks[0].Result)
	}
	// A kept result never counts toward the clearing: a large answer alone clears nothing.
	long := strings.Repeat("y", 49<<10)
	only := []model.Message{msgs[0], {Role: model.User, Blocks: []model.Block{{Kind: model.ToolResult, CallID: "q1", Result: long}}}, msgs[4], msgs[5]}
	if again := clearRead(only, 48<<10, keep, true); again[1].Blocks[0].Result != long {
		t.Fatal("a kept result was cleared, or counted toward a clearing")
	}
	// The show tool is the one kept: it puts components in the owner's chat.
	if !shows(show.New()) {
		t.Fatal("the show tool doesn't say it shows")
	}
}
