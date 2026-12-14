package planque

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
)

// The tool's words name the one exception to connecting the describing tool
// first: a Stripe refund goes on a connection of its own, whose first and only
// tools call is the refund alone, so planque brings its reads and profile.
func TestTheToolSaysAStripeRefundGoesOnAConnectionOfItsOwn(t *testing.T) {
	spec := New("https://planque.example", "account-example", "test-own-key", nil).Spec()
	for _, want := range []string{
		StripeRefundAsk,
		`"stripe_api_operation_id":"PostRefunds","livemode":false`,
		"Never ask stripe_api_details or any other tool on that connection first",
	} {
		if !strings.Contains(spec.Description, want) {
			t.Errorf("the tool's description doesn't say %q", want)
		}
	}
	// The exception follows the general rule it narrows.
	if g, e := strings.Index(spec.Description, "connect the describing tool first"), strings.Index(spec.Description, StripeRefundAsk); g < 0 || e < g {
		t.Errorf("the exception isn't after the rule it narrows: %d %d", g, e)
	}
}

func toolsFixture(t *testing.T, status int, body string) *Tool {
	t.Helper()
	return New("https://planque.example", "account-example", "test-own-key", &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/accounts/account-example/grants/grant-example/tools" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})})
}

const refundTools = `{"action":"tools","grant":"grant-example","tools":[{"tool":"stripe_api_write","name":"stripe_refund","title":"Stripe refund","fixed_arguments":{"stripe_api_operation_id":"PostRefunds","livemode":false}}]}`

// planque's refusal of a refund on a Stripe connection that already holds
// tools is Coach's request to make again, never the app's red line: by
// planque's code once it sends one, and by its status and words until then.
// Any other refusal keeps planque's own code.
func TestARefundOnAStripeConnectionWithToolsIsCoachsToAskAgain(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		coach  bool
		code   string
	}{
		"words, 409":          {409, `{"error":"refunds go on a Stripe connection of their own, with their case reads: ask for them on a new Stripe connection"}`, true, tool.CodeCoachRequest},
		"code":                {409, `{"error":"reworded by planque","code":"stripe_refunds_own_connection"}`, true, tool.CodeCoachRequest},
		"other 409":           {409, `{"error":"tool stripe_api_details is already on this grant","code":"tool_twice"}`, false, "tool_twice"},
		"words, 400":          {400, `{"error":"refunds go on a Stripe connection of their own, with their case reads"}`, false, ""},
		"words, another code": {409, `{"error":"refunds go on a Stripe connection of their own","code":"grant_pending"}`, false, "grant_pending"},
	} {
		r, err := toolsFixture(t, c.status, c.body).Call(context.Background(), json.RawMessage(refundTools))
		if err != nil || !r.IsError {
			t.Fatalf("%s: %+v %v", name, r, err)
		}
		if r.Code != c.code || strings.Contains(r.Text, StripeRefundRedo) != c.coach {
			t.Errorf("%s: code %q, says the redo %v; want %q, %v", name, r.Code, strings.Contains(r.Text, StripeRefundRedo), c.code, c.coach)
		}
	}
}
