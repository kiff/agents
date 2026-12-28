package anthropic_test

import (
	"context"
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
)

// Each kind of refusal has a code of ours in the log, whether the API says it
// before its answer or within it, and none of the API's words go there.
func TestTheLogNamesWhichRefusalItWas(t *testing.T) {
	kinds := []error{model.ErrProviderBalance, model.ErrProviderLimit, model.ErrToolsRefused, model.ErrContextOverflow, model.ErrOutputBlocked, model.ErrRequestRefused}
	for _, c := range []struct {
		name, kind, says string
		streamed         bool
		want             error
		code             string
	}{
		{"our balance", "invalid_request_error", "Your credit balance is too low to access the Anthropic API.", false, model.ErrProviderBalance, "model.balance"},
		{"our own limit", "invalid_request_error", "You have reached your specified API usage limits. You will regain access on 2027-01-01.", false, model.ErrProviderLimit, "model.account_limit"},
		{"a tool", "invalid_request_error", "tools.0.custom.input_schema: invalid", false, model.ErrToolsRefused, "model.tools_refused"},
		{"too long", "invalid_request_error", "prompt is too long: 210000 tokens > 200000 maximum", false, model.ErrContextOverflow, "model.context_overflow"},
		{"held back by the filter", "invalid_request_error", "Output blocked by content filtering policy", true, model.ErrOutputBlocked, "model.output_blocked"},
		{"what we sent", "invalid_request_error", "messages: text content blocks must be non-empty", false, model.ErrRequestRefused, "model.request_refused"},
		{"what we sent, said within the answer", "invalid_request_error", "messages: secret-word", true, model.ErrRequestRefused, "model.request_refused"},
		{"an outage", "overloaded_error", "Overloaded", true, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":%q}}`, c.kind, c.says)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if c.streamed {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "event: error\ndata: %s\n\n", body)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, body)
			}))
			defer srv.Close()
			m := anthropic.New(option.WithBaseURL(srv.URL), option.WithAPIKey("k"), option.WithMaxRetries(0))
			_, err := m.Turn(context.Background(), model.Request{Model: "m", MaxTokens: 10, Tools: []model.ToolSpec{{Name: "app_list", InputSchema: []byte(`{"type":"object"}`)}},
				Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Hi"}}}}}, nil)
			if err == nil {
				t.Fatal("a refused turn came back as an answer")
			}
			for _, k := range kinds {
				if errors.Is(err, k) != (k == c.want) {
					t.Errorf("%v, and %q", err, k)
				}
			}
			why := logsafe.Why(err)
			if !strings.Contains(why, c.code) || c.want == nil && strings.Contains(why, "model.") {
				t.Errorf("the log says %q, want %q in it", why, c.code)
			}
			for _, word := range strings.Fields(c.says) {
				if len(word) > 9 && strings.Contains(why, word) {
					t.Errorf("the log holds the API's own word %q: %q", word, why)
				}
			}
		})
	}
}

// Bedrock names its refusals another way: no type in the body, and its kind in
// a header. Each has the same code as the Claude API's, so a run that outgrew
// the window is known as one there too.
func TestBedrocksRefusalsAreKnownToo(t *testing.T) {
	kinds := []error{model.ErrProviderBalance, model.ErrProviderLimit, model.ErrToolsRefused, model.ErrContextOverflow, model.ErrOutputBlocked, model.ErrRequestRefused}
	for _, c := range []struct {
		name, header, says string
		status             int
		want               error
	}{
		{"too long, in the model's words", "ValidationException", "prompt is too long: 1000001 tokens > 1000000 maximum", 400, model.ErrContextOverflow},
		{"too long, in Bedrock's words", "ValidationException:http://internal.amazon.com/coral/com.amazon.bedrock/", "Input is too long for requested model.", 400, model.ErrContextOverflow},
		{"too long with its answer", "ValidationException", "input length and `max_tokens` exceed context limit: 999000 + 32000 > 1000000", 400, model.ErrContextOverflow},
		{"what we sent", "ValidationException", "messages: text content blocks must be non-empty", 400, model.ErrRequestRefused},
		{"a kind nobody told us", "", "Input is too long for requested model.", 400, nil},
		{"no right to it", "AccessDeniedException", "Input is too long for requested model.", 403, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if c.header != "" {
					w.Header().Set("x-amzn-errortype", c.header)
				}
				w.WriteHeader(c.status)
				fmt.Fprintf(w, `{"message":%q}`, c.says)
			}))
			defer srv.Close()
			m := anthropic.New(option.WithBaseURL(srv.URL), option.WithAPIKey("k"), option.WithMaxRetries(0))
			_, err := m.Turn(context.Background(), model.Request{Model: "m", MaxTokens: 10,
				Messages: []model.Message{{Role: model.User, Blocks: []model.Block{{Kind: model.Text, Text: "Hi"}}}}}, nil)
			if err == nil {
				t.Fatal("a refused turn came back as an answer")
			}
			for _, k := range kinds {
				if errors.Is(err, k) != (k == c.want) {
					t.Errorf("%v, and %q", err, k)
				}
			}
		})
	}
}
