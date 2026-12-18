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

// Coach saves a standard domain by its slug and nothing else: KIFF writes it
// from its own catalogue (PUT /v1/me/domain/draft?template=), with Coach's
// key and no body, and Coach gets KIFF's own lines back. Anything but a slug,
// YAML included, never reaches KIFF; KIFF's refusal comes back in its words.
func TestADomainDraftIsSavedByItsSlugAlone(t *testing.T) {
	var asked []string
	kiff := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = append(asked, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+r.Header.Get("Authorization")+" body="+string(body))
		if r.URL.Query().Get("template") == "taken" {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"persons_draft","message":"the person has a domain draft of their own open; yours wasn't saved. Tell them, and ask whether to replace it"}`))
			return
		}
		_, _ = w.Write([]byte(`{"yaml":"domain: refunds","digest":"sha256:ab","prepared_by":"coach","lines":[{"group":"asks_first","words":"Refunds ask you first"}]}`))
	}))
	defer kiff.Close()
	dt := NewDomain(&drafts.Service{KIFF: kiffapi.New(kiff.URL, nil)}, "kiff_setup_key")
	if dt == nil {
		t.Fatal("no tool on a KIFF that saves domain drafts")
	}
	if dt.Spec().Name != "kiff_domain_draft" {
		t.Fatalf("name %q", dt.Spec().Name)
	}
	ctx := context.Background()

	r, err := dt.Call(ctx, json.RawMessage(`{"template":"card-refund"}`))
	if err != nil || r.IsError || !strings.Contains(r.Text, `"saved":true`) || !strings.Contains(r.Text, "Refunds ask you first") {
		t.Fatalf("saved: %+v %v", r, err)
	}
	if len(asked) != 1 || asked[0] != "PUT /v1/me/domain/draft?template=card-refund Bearer kiff_setup_key body=" {
		t.Fatalf("asked %q", asked)
	}

	for _, in := range []string{`{"template":"card-refund","yaml":"domain: x"}`, `{"template":"Card Refund"}`, `{"template":""}`, `{}`} {
		r, err := dt.Call(ctx, json.RawMessage(in))
		if err != nil || !r.IsError || r.Code != tool.CodeCoachRequest {
			t.Fatalf("%s: %+v %v", in, r, err)
		}
	}
	if len(asked) != 1 {
		t.Fatalf("a refused input reached KIFF: %q", asked)
	}

	r, err = dt.Call(ctx, json.RawMessage(`{"template":"taken"}`))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "not saved: the person has a domain draft of their own open") {
		t.Fatalf("KIFF's refusal: %+v %v", r, err)
	}
}
