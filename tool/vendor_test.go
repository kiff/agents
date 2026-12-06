package tool_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// bot is a gateway tool KIFF lists with a vendor name.
type bot struct{ gateway bool }

func (b bot) Spec() model.ToolSpec                                       { return model.ToolSpec{Name: "post_to_slack"} }
func (b bot) Access() tool.Access                                        { return tool.Write }
func (b bot) Gateway() bool                                              { return b.gateway }
func (b bot) Call(context.Context, json.RawMessage) (tool.Result, error) { return tool.Result{}, nil }
func (b bot) VendorTool() string                                         { return "SLACKBOT_SEND_MESSAGE" }

// wrapper changes how a run calls the tool it wraps and says nothing of its
// vendor itself: only Unwrap.
type wrapper struct{ tool.Tool }

func (w wrapper) Unwrap() tool.Tool { return w.Tool }

// hiding wraps a tool without Unwrap: what it wraps is out of reach.
type hiding struct{ tool.Tool }

// A tool's vendor name is read through any number of wrappers, so none
// hides it; only a gateway tool has one, and a wrapper with no Unwrap ends
// the reading.
func TestAVendorNameIsReadThroughWrappers(t *testing.T) {
	for _, c := range []struct {
		name string
		t    tool.Tool
		want string
	}{
		{"the tool", bot{gateway: true}, "SLACKBOT_SEND_MESSAGE"},
		{"wrapped once", wrapper{bot{gateway: true}}, "SLACKBOT_SEND_MESSAGE"},
		{"wrapped twice", wrapper{wrapper{bot{gateway: true}}}, "SLACKBOT_SEND_MESSAGE"},
		{"not a gateway tool", wrapper{bot{}}, ""},
		{"behind a wrapper with no Unwrap", wrapper{hiding{bot{gateway: true}}}, ""},
		{"none", nil, ""},
	} {
		if got := tool.VendorOf(c.t); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
