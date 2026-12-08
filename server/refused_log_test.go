package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	sdk "github.com/anthropics/anthropic-sdk-go"

	"github.com/kiff/agents/logsafe"
	"github.com/kiff/agents/logsafe/anthropiclog"
)

var describe sync.Once

// A run whose turn Bedrock refused logs "run failed" with the codes the
// describer reads of Bedrock's answer: its status, error type, request id and
// the field its message starts with, never the message's words.
func TestARunBedrockRefusedLogsItsCodes(t *testing.T) {
	describe.Do(func() { logsafe.Describe(anthropiclog.Parts) })
	f := newRunFixture(t)
	f.putAgent("t1", "payouts")
	u, _ := url.Parse("https://bedrock-runtime.eu-west-1.amazonaws.com/model/x/invoke")
	h := http.Header{}
	h.Set("x-amzn-requestid", "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0")
	h.Set("x-amzn-errortype", "ValidationException:http://internal.amazon.com/coral/com.amazon.bedrock/")
	refused := &sdk.Error{StatusCode: 400, Request: &http.Request{Method: "POST", URL: u}, Response: &http.Response{StatusCode: 400, Header: h}}
	if err := json.Unmarshal([]byte(`{"message":"messages.1.role: Hi Anna, the invoice is attached"}`), refused); err != nil {
		t.Fatal(err)
	}
	f.runner.failing = fmt.Errorf("agent: the turn: %w", refused)
	if code, _ := f.stream("t1", "POST", "/agents/payouts/runs", `{"input":"x"}`); code != 200 {
		t.Fatalf("got %d", code)
	}
	logs := f.logs.String()
	var line string
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, "run failed") {
			line = l
		}
	}
	for _, w := range []string{"anthropic:400", "anthropic_type:ValidationException", "anthropic_request:0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", "anthropic_field:messages.1.role"} {
		if !strings.Contains(line, w) {
			t.Errorf("the run failed line doesn't say %s: %q", w, line)
		}
	}
	if strings.Contains(logs, "Anna") || strings.Contains(logs, "invoice") {
		t.Errorf("the log carries the message: %s", logs)
	}
}
