package drafts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiff/agents/drafts"
	"github.com/kiff/agents/drafts/kiffapi"
	"github.com/kiff/agents/tool"
)

// Coach saves the domain the person built by their answers alone: KIFF writes
// it from the walk (PUT /v1/me/domain/draft/built), sent as the body with
// Coach's key, and Coach gets KIFF's own lines back. A walk with anything
// else, YAML or a slug included, never reaches KIFF; KIFF's refusal comes back
// in its words.
func TestABuiltDomainIsSavedFromTheWalkAlone(t *testing.T) {
	var asked []string
	kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = append(asked, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+r.Header.Get("Authorization")+" body="+string(body))
		if strings.Contains(string(body), `"thing":"unworded"`) || strings.Contains(string(body), `"thing":""`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"built_walk_invalid","message":"names.fr can't word this domain: no name for CONFIRM; name the thing, every state and every action in the person's words"}`))
			return
		}
		_, _ = w.Write([]byte(`{"yaml":"domain: bookings","digest":"sha256:cd","prepared_by":"coach","lines":[{"group":"asks_first","words":"Confirming a booking asks you first"}]}`))
	}))
	defer kiff.Close()
	bt := NewBuilt(&drafts.Service{KIFF: kiffapi.New(kiff.URL, nil)}, "kiff_setup_key")
	if bt == nil {
		t.Fatal("no tool on a KIFF that saves built domains")
	}
	if bt.Spec().Name != "kiff_domain_built" {
		t.Fatalf("name %q", bt.Spec().Name)
	}
	ctx := context.Background()

	walk := `{"thing":"booking","states":["REQUESTED","CONFIRMED"],"actions":[{"name":"CONFIRM","from":["REQUESTED"],"to":"CONFIRMED"}],` +
		`"asks":["CONFIRM"],"names":{"en":{"the":"the booking","states":{"REQUESTED":"requested","CONFIRMED":"confirmed"},"actions":{"CONFIRM":"confirm"}}}}`
	r, err := bt.Call(ctx, json.RawMessage(walk))
	if err != nil || r.IsError || !strings.Contains(r.Text, `"saved":true`) || !strings.Contains(r.Text, "Confirming a booking asks you first") {
		t.Fatalf("saved: %+v %v", r, err)
	}
	if len(asked) != 1 || asked[0] != "PUT /v1/me/domain/draft/built? Bearer kiff_setup_key body="+walk {
		t.Fatalf("asked %q", asked)
	}

	// No asks is an empty list, never null: KIFF reads the walk strictly.
	noAsks := `{"thing":"booking","states":["REQUESTED"],"actions":[{"name":"CANCEL","from":["REQUESTED"]}],"names":{"en":{"the":"the booking"}}}`
	if r, err := bt.Call(ctx, json.RawMessage(noAsks)); err != nil || r.IsError || !strings.HasSuffix(asked[1], `"asks":[],"names":{"en":{"the":"the booking"}}}`) {
		t.Fatalf("no asks: %+v %v %q", r, err, asked[1])
	}

	for _, in := range []string{
		`{"thing":"booking","states":["A"],"actions":[{"name":"B","from":["A"]}],"names":{"en":{}},"yaml":"domain: x"}`,
		`{"thing":"booking","states":["A"],"actions":[{"name":"B","from":["A"],"amount":5}],"names":{"en":{}}}`,
		`{"template":"card-refund"}`,
		`{"thing":"booking","states":["A"],"actions":[{"name":"B","from":["A"]}],"names":{"en":{}}} {}`,
		`not json`,
	} {
		r, err := bt.Call(ctx, json.RawMessage(in))
		if err != nil || !r.IsError || r.Code != tool.CodeCoachRequest {
			t.Fatalf("%s: %+v %v", in, r, err)
		}
	}
	if len(asked) != 2 {
		t.Fatalf("a refused input reached KIFF: %q", asked)
	}

	// An empty walk is KIFF's to refuse, in its words: the tool judges the shape alone.
	r, err = bt.Call(ctx, json.RawMessage(`{"thing":"","states":[],"actions":[],"names":{}}`))
	if err != nil || !r.IsError || r.Code == tool.CodeCoachRequest || !strings.HasPrefix(r.Text, "not saved: ") || len(asked) != 3 {
		t.Fatalf("an empty walk: %+v %v %q", r, err, asked)
	}

	r, err = bt.Call(ctx, json.RawMessage(strings.Replace(walk, `"thing":"booking"`, `"thing":"unworded"`, 1)))
	if err != nil || !r.IsError || r.Code == tool.CodeCoachRequest || !strings.HasPrefix(r.Text, "not saved: names.fr can't word this domain") {
		t.Fatalf("KIFF's refusal: %+v %v", r, err)
	}
}
