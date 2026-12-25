package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/tool"
)

// connects is an own tool with a field its schema marks as never read back.
type connects struct{}

func (connects) Spec() model.ToolSpec {
	return model.ToolSpec{Name: "connect", InputSchema: json.RawMessage(`{"type":"object","properties":{"app":{"type":"string"},"code":{"type":"string","writeOnly":true}}}`)}
}
func (connects) Access() tool.Access { return tool.Own }
func (connects) Gateway() bool       { return false }
func (connects) Call(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}

// A refused request that stays in the chat keeps no field its tool marks as never read back.
func TestARefusedRequestKeepsNoHiddenField(t *testing.T) {
	b := ownRefused(connects{}, "connect", json.RawMessage(`{"app":"mail","code":"4711"}`), tool.Result{Text: "not offered here", IsError: true, Asked: true})
	if line := RefusedLine(b); !strings.Contains(line, `"app":"mail"`) || !strings.Contains(line, HiddenValue) || strings.Contains(line, "4711") {
		t.Errorf("the chat keeps %s", line)
	}
}
