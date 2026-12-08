package anthropic_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/option"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/model"
	"github.com/kiff/agents/model/anthropic"
	"github.com/kiff/agents/skill"
	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/deliverfile"
	"github.com/kiff/agents/tool/drafts"
	"github.com/kiff/agents/tool/followup"
	"github.com/kiff/agents/tool/kiff"
	"github.com/kiff/agents/tool/memory"
	"github.com/kiff/agents/tool/outcome"
	"github.com/kiff/agents/tool/planque"
	"github.com/kiff/agents/tool/result"
	"github.com/kiff/agents/tool/show"
	workspacetool "github.com/kiff/agents/tool/workspace"
	"github.com/kiff/agents/workspace"
)

// updateItem is a connector's tool whose schema has a root anyOf, as tafs'
// update_item lists it: the API refuses the whole turn for one.
const updateItem = `{"type":"object","additionalProperties":false,"required":["id"],` +
	`"anyOf":[{"required":["set"]},{"required":["add_steps"]}],` +
	`"properties":{"id":{"type":"string"},"set":{"type":"object","properties":{"headline":{"oneOf":[{"type":"null"},{"$ref":"#/$defs/text"}]}}},"add_steps":{"type":"array","items":{"$ref":"#/$defs/text"}}},` +
	`"$defs":{"text":{"type":"object","properties":{"type":{"const":"text"},"value":{"type":"string"}}}}}`

// builtIn is every tool the Builder can add of its own, beside a gateway's.
func builtIn() []tool.Tool {
	return []tool.Tool{
		memory.New(nil, "t1", "a1", 1),
		show.New(),
		followup.New(nil, nil, "t1", "a1", 1),
		kiff.NewYourStep("https://kiff.test", "k", nil),
		drafts.New(nil, "t1", "k"),
		planque.New("https://planque.test", "t1", "k", nil),
		workspacetool.New(nil, workspace.Key{}),
		deliverfile.New(nil, "t1", "a1", "r1", nil),
		result.New(nil, "t1", "a1", "r1", nil),
		outcome.New([]string{"done", "not_done"}),
		skill.NewTool(nil),
	}
}

// rootCombinators are what no input_schema the adapter sends may have at its
// root.
var rootCombinators = []string{"oneOf", "anyOf", "allOf", "not"}

// Every tool the runner can send, the built-in ones and a connector's with a
// root anyOf, goes out with an input_schema the API takes at its root: type
// object and no oneOf, anyOf, allOf or not. A built-in tool's schema goes out
// as it is; the connector's loses only its root rule, said in its
// description instead.
func TestEveryToolsSchemaIsValidAtItsRoot(t *testing.T) {
	specs := []model.ToolSpec{{Name: "tafs_update_item", Description: "Update one of your items.", InputSchema: json.RawMessage(updateItem)}}
	for _, tl := range builtIn() {
		specs = append(specs, tl.Spec())
	}
	body := sent(t, model.Request{Model: "test-model", MaxTokens: 64,
		Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Hi."}}}}, Tools: specs})
	tools := body["tools"].([]any)
	if len(tools) < len(specs) {
		t.Fatalf("sent %d tools of %d", len(tools), len(specs))
	}
	for i, spec := range specs {
		sentTool := tools[i].(map[string]any)
		if sentTool["name"] != spec.Name {
			t.Fatalf("tool %d is %v, want %s", i, sentTool["name"], spec.Name)
		}
		in := sentTool["input_schema"].(map[string]any)
		if in["type"] != "object" {
			t.Errorf("%s: root type %v", spec.Name, in["type"])
		}
		for _, k := range rootCombinators {
			if _, ok := in[k]; ok {
				t.Errorf("%s: sent a root %s", spec.Name, k)
			}
		}
		var want map[string]any
		if err := json.Unmarshal(spec.InputSchema, &want); err != nil {
			t.Fatalf("%s: %v", spec.Name, err)
		}
		for _, k := range rootCombinators {
			delete(want, k)
		}
		want["type"] = "object"
		if fmt.Sprint(in) != fmt.Sprint(want) {
			t.Errorf("%s: sent %v\nwant %v", spec.Name, in, want)
		}
	}
	desc, _ := tools[0].(map[string]any)["description"].(string)
	if desc != "Update one of your items.\n\nGive at least one of: set, add_steps." {
		t.Errorf("the description is %q", desc)
	}
}

// A rule that isn't only a choice of required arguments is taken out
// unsaid: the tool's server still checks it.
func TestARootRuleThatIsNotAChoiceIsTakenOutUnsaid(t *testing.T) {
	schema := `{"type":"object","properties":{"a":{"type":"string"}},"oneOf":[{"properties":{"a":{"const":"x"}}},{"required":["a"]}],"not":{"required":["b"]}}`
	body := sent(t, model.Request{Model: "test-model", MaxTokens: 64,
		Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Hi."}}}},
		Tools:    []model.ToolSpec{{Name: "pick", Description: "Pick one.", InputSchema: json.RawMessage(schema)}}})
	tl := body["tools"].([]any)[0].(map[string]any)
	in := tl["input_schema"].(map[string]any)
	if _, ok := in["oneOf"]; ok {
		t.Error("sent the root oneOf")
	}
	if _, ok := in["not"]; ok {
		t.Error("sent the root not")
	}
	if tl["description"] != "Pick one." {
		t.Errorf("the description is %q", tl["description"])
	}
}

// A turn Bedrock refuses for one of its tools is ErrToolsRefused, like the
// Claude API's, and says the tool's name: the words name only its place.
func TestATurnRefusedForAToolNamesTheTool(t *testing.T) {
	logsafe.Describe(anthropic.ToolParts)
	for _, c := range []struct {
		name    string
		header  string
		body    string
		refused bool
		tool    string
	}{
		{"Bedrock", "ValidationException:http://internal.amazon.com/coral/com.amazon.bedrock/", `{"message":"tools.1.custom.input_schema: JSON schema is invalid"}`, true, "tafs_update_item"},
		{"the Claude API", "", `{"type":"error","error":{"type":"invalid_request_error","message":"tools.0.custom.name: String should match pattern"}}`, true, "show"},
		{"Bedrock, a place past the tools", "ValidationException", `{"message":"tools.9.custom.input_schema: invalid"}`, true, ""},
		{"Bedrock, another refusal", "ValidationException", `{"message":"messages.1.content: invalid"}`, false, ""},
		{"Bedrock, another error type", "ThrottlingException", `{"message":"tools.1.custom: slow down"}`, false, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if c.header != "" {
				w.Header().Set("x-amzn-errortype", c.header)
			}
			w.WriteHeader(400)
			_, _ = w.Write([]byte(c.body))
		}))
		m := anthropic.New(option.WithBaseURL(srv.URL), option.WithAPIKey("test"), option.WithMaxRetries(0))
		_, err := m.Turn(context.Background(), model.Request{Model: "claude-sonnet-5-5", MaxTokens: 64,
			Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Hi."}}}},
			Tools: []model.ToolSpec{{Name: "show", InputSchema: json.RawMessage(`{"type":"object"}`)},
				{Name: "tafs_update_item", InputSchema: json.RawMessage(updateItem)}}}, nil)
		srv.Close()
		if got := errors.Is(err, model.ErrToolsRefused); got != c.refused {
			t.Errorf("%s: ErrToolsRefused = %v, want %v (%v)", c.name, got, c.refused, err)
		}
		why := logsafe.Why(err)
		if c.tool != "" && !strings.Contains(why, "anthropic_tool:"+c.tool) {
			t.Errorf("%s: %q doesn't name %s", c.name, why, c.tool)
		}
		if c.tool == "" && strings.Contains(why, "anthropic_tool:") {
			t.Errorf("%s: %q names a tool", c.name, why)
		}
		if c.refused && anthropic.FallsBack(err) {
			t.Errorf("%s: fell back", c.name)
		}
	}
}
