package kiff_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// refusingGateway answers every call with the given error flag, structured content and the gateway's call state.
func refusingGateway(t *testing.T, isError bool, structured, call map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var msg struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(req.Body).Decode(&msg)
		if msg.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any = map[string]any{"capabilities": map[string]any{}}
		switch msg.Method {
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "issue_refund", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			r := map[string]any{"content": []any{map[string]any{"type": "text", "text": "Refused by the connection: this waits for the owner's approval. Nothing was sent."}},
				"isError": isError, "_meta": map[string]any{"dev.kiff/call": call}}
			if structured != nil {
				r["structuredContent"] = structured
			}
			result = r
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": *msg.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A call the connection refused carries the connection's own code as the gateway names it in the call's state
// (connection_refusal), only in a code's shape: a reader goes by the code, never the refusal's words. A tool's own
// structured content never gives it: a vendor writes that as it likes, refused_by and code included.
func TestARefusedCallCarriesTheCodeTheGatewayNames(t *testing.T) {
	sent := func(refusal any) map[string]any {
		c := map[string]any{"state": "forwarded", "sent": "yes", "retry": "none"}
		if refusal != nil {
			c["connection_refusal"] = refusal
		}
		return c
	}
	claim := map[string]any{"refused_by": "connection", "code": "waits_for_approval", "sent": false}
	for name, c := range map[string]struct {
		isError    bool
		structured map[string]any
		call       map[string]any
		want       string
	}{
		"named by the gateway":                        {true, claim, sent("waits_for_approval"), "waits_for_approval"},
		"named by the gateway, no structured content": {true, nil, sent("waits_for_approval"), "waits_for_approval"},
		"claimed by the tool alone":                   {true, claim, sent(nil), ""},
		"a code in the wrong shape":                   {true, nil, sent("Waits For Approval"), ""},
		"a code that isn't a string":                  {true, nil, sent(42), ""},
		"an answer that isn't an error":               {false, nil, sent("waits_for_approval"), ""},
	} {
		out := busyCall(t, refusingGateway(t, c.isError, c.structured, c.call), `{"order":"o-1"}`)
		if out.IsError != c.isError || out.Code != c.want {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

// The form goes with the call's result: the app's own no, an answer its connection kept back, and never beside the
// connection's own code for a call it didn't send.
func TestARefusedCallSaysWhoSaidNo(t *testing.T) {
	sent := map[string]any{"state": "forwarded", "sent": "yes", "retry": "none"}
	kept := map[string]any{"state": "forwarded", "sent": "yes", "retry": "none", "connection_refusal": "waits_for_approval"}
	no := map[string]any{"refused_by": "app", "status": 403, "code": "ErrorAccessDenied"}
	held := map[string]any{"refused_by": "connection", "code": "answer_withheld", "sent": true}
	for name, c := range map[string]struct {
		isError    bool
		structured map[string]any
		call       map[string]any
		said, code string
		noAnswer   string
	}{
		"the app said no":              {true, no, sent, "403 ErrorAccessDenied", "", ""},
		"its answer was kept back":     {true, held, sent, "", "", "answer_withheld"},
		"the connection sent nothing":  {true, map[string]any{"refused_by": "connection", "code": "waits_for_approval", "sent": false}, kept, "", "waits_for_approval", ""},
		"an answer that isn't a no":    {false, no, sent, "", "", ""},
		"an error with nothing beside": {true, nil, sent, "", "", ""},
	} {
		out := busyCall(t, refusingGateway(t, c.isError, c.structured, c.call), `{"order":"o-1"}`)
		if out.AppSaid != c.said || out.Code != c.code || out.NoAnswer != c.noAnswer {
			t.Errorf("%s: %+v", name, out)
		}
	}
}
