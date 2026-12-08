package anthropiclog

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	sdk "github.com/anthropics/anthropic-sdk-go"

	"github.com/kiff/agents/logsafe"
)

const words = "Hi Anna, the invoice for 12 rue Exemple is attached"

// refused is the Claude API's answer as the SDK makes it: the status, the
// request id, and the body it unmarshals.
func refused(t *testing.T, status int, body string) *sdk.Error {
	t.Helper()
	u, _ := url.Parse("https://api.anthropic.com/v1/messages")
	e := &sdk.Error{StatusCode: status, RequestID: "req_011CTestId", Request: &http.Request{Method: "POST", URL: u}, Response: &http.Response{StatusCode: status}}
	if err := json.Unmarshal([]byte(body), e); err != nil {
		t.Fatal(err)
	}
	return e
}

// A refused turn says its status, the API's error type, its request id and
// the field the API named, never the API's words after it, which can quote
// what was sent.
func TestARefusedTurnSaysItsCodesNeverTheAPIsWords(t *testing.T) {
	logsafe.Describe(Parts)
	cases := []struct {
		body  string
		want  []string
		field bool
	}{
		{`{"type":"error","error":{"type":"invalid_request_error","message":"tools: Tool names must be unique. ` + words + `"}}`,
			[]string{"anthropic:400", "anthropic_type:invalid_request_error", "anthropic_request:req_011CTestId", "anthropic_field:tools"}, true},
		{`{"type":"error","error":{"type":"invalid_request_error","message":"messages.3.content.0.image.source.base64: ` + words + `"}}`,
			[]string{"anthropic:400", "anthropic_field:messages.3.content.0.image.source.base64"}, true},
		// A message that doesn't start with a field gives none.
		{`{"type":"error","error":{"type":"invalid_request_error","message":"` + words + `: and more"}}`,
			[]string{"anthropic:400", "anthropic_type:invalid_request_error"}, false},
		{`{"type":"error","error":{"type":"not_found_error","message":"model: ` + words + `"}}`,
			[]string{"anthropic:400", "anthropic_type:not_found_error", "anthropic_field:model"}, true},
	}
	for _, c := range cases {
		why := logsafe.Why(fmt.Errorf("agent: the turn: %w", refused(t, 400, c.body)))
		for _, w := range c.want {
			if !strings.Contains(why, w) {
				t.Errorf("%q doesn't say %s", why, w)
			}
		}
		if !c.field && strings.Contains(why, "anthropic_field:") {
			t.Errorf("%q names a field the message didn't start with", why)
		}
		for _, w := range []string{"Anna", "invoice", "Exemple", "unique"} {
			if strings.Contains(why, w) {
				t.Errorf("%q carries the API's words (%s)", why, w)
			}
		}
	}
	// An error the API didn't answer isn't read.
	if p := Parts(fmt.Errorf("dial: %s", words)); p != nil {
		t.Errorf("read %v of an error the API didn't answer", p)
	}
	// A body that isn't JSON names no field.
	if f := fieldOf("tools: " + words); f != "" {
		t.Errorf("named %q from a body that isn't JSON", f)
	}
}

// bedrockRefused is a turn Bedrock refused, as the SDK makes it: no
// request-id header and no {"error":{…}} envelope, but Bedrock's own
// x-amzn-requestid and x-amzn-errortype headers and a top-level message.
func bedrockRefused(t *testing.T, status int, errType, body string) *sdk.Error {
	t.Helper()
	u, _ := url.Parse("https://bedrock-runtime.eu-west-1.amazonaws.com/model/x/invoke")
	h := http.Header{}
	h.Set("x-amzn-requestid", "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0")
	if errType != "" {
		h.Set("x-amzn-errortype", errType)
	}
	e := &sdk.Error{StatusCode: status, Request: &http.Request{Method: "POST", URL: u}, Response: &http.Response{StatusCode: status, Header: h}}
	if err := json.Unmarshal([]byte(body), e); err != nil {
		t.Fatal(err)
	}
	return e
}

// A turn Bedrock refused says its status, Bedrock's error type, its request
// id and the field its message starts with, never its words.
func TestATurnBedrockRefusedSaysItsCodesNeverItsWords(t *testing.T) {
	logsafe.Describe(Parts)
	cases := []struct {
		errType, body string
		want, not     []string
	}{
		{"ValidationException:http://internal.amazon.com/coral/com.amazon.bedrock/", `{"message":"messages.1.role: ` + words + `"}`,
			[]string{"anthropic:400", "anthropic_type:ValidationException", "anthropic_request:0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", "anthropic_field:messages.1.role"}, nil},
		// A message that doesn't start with a field gives none; no
		// errortype header gives no type.
		{"", `{"message":"` + words + `: and more"}`,
			[]string{"anthropic:400", "anthropic_request:0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"}, []string{"anthropic_field:", "anthropic_type:"}},
		// A header that isn't a plain name isn't said.
		{"Validation Exception " + words, `{"message":"x"}`,
			[]string{"anthropic:400"}, []string{"anthropic_type:"}},
	}
	for _, c := range cases {
		why := logsafe.Why(fmt.Errorf("agent: the turn: %w", bedrockRefused(t, 400, c.errType, c.body)))
		for _, w := range c.want {
			if !strings.Contains(why, w) {
				t.Errorf("%q doesn't say %s", why, w)
			}
		}
		for _, w := range append(c.not, "Anna", "invoice", "Exemple", "amazon.com") {
			if strings.Contains(why, w) {
				t.Errorf("%q says %s", why, w)
			}
		}
	}
	// The Claude API's own type and request id win over any header.
	e := refused(t, 400, `{"type":"error","error":{"type":"invalid_request_error","message":"tools: x"}}`)
	e.Response.Header = http.Header{"X-Amzn-Errortype": {"ValidationException"}, "X-Amzn-Requestid": {"other"}}
	if p := strings.Join(Parts(e), " "); !strings.Contains(p, "anthropic_type:invalid_request_error") || !strings.Contains(p, "anthropic_request:req_011CTestId") {
		t.Errorf("%q", p)
	}
}
