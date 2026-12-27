package planque_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/tool"
	"github.com/kiff/agents/tool/planque"
)

// setting is planque as it takes a taf's tools, and what each such request said of the person's own words.
func setting(t *testing.T) (*planque.Tool, *[][]string) {
	t.Helper()
	var said [][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var sent map[string]json.RawMessage
		_ = json.Unmarshal(body, &sent)
		switch raw, says := sent["person_wrote"]; {
		case strings.HasSuffix(r.URL.Path, "/tools"):
			var wrote []string
			if !says || json.Unmarshal(raw, &wrote) != nil || wrote == nil {
				t.Errorf("tools are set with no word of what the person wrote: %s", body)
			}
			said = append(said, wrote)
		case says:
			t.Errorf("%s is told what the person wrote: %s", r.URL.Path, body)
		}
		_, _ = w.Write([]byte(`{"id":"grt_2","status":"listed","entry":"connector:composio:outlook","account_name":"ana@shop.example","mailbox":"ana@home.example"}`))
	}))
	t.Cleanup(srv.Close)
	return planque.New(srv.URL, "tnt_1", "k_setup", nil), &said
}

func inChat(typed, chose string) context.Context {
	ctx := tool.WithTyped(context.Background(), func() string { return typed })
	return tool.WithChose(ctx, func() string { return chose })
}

// Invariant: planque hears that the person gave an address only where they typed it, or picked it among several
// Category: disclosure
// Attack: an address from a mail, a page, an account's name or the agent's own words is fixed as the one its person meant
// Refused: it isn't among what they wrote, so planque refuses the tool that sends to it
func TestAnAddressIsThePersonsOnlyInTheirOwnWords(t *testing.T) {
	const me = `{"to":"ana@home.example"}`
	for name, c := range map[string]struct {
		typed, chose, fixed string
		want                []string
	}{
		"nothing said":                      {"mail it to me", "", me, []string{}},
		"typed":                             {"mail it to ana@home.example, please", "", me, []string{"ana@home.example"}},
		"typed at the end":                  {"Send it to ana@home.example.", "", me, []string{"ana@home.example"}},
		"typed in other capitals":           {"to Ana@Home.example", "", me, []string{"ana@home.example"}},
		"fixed in other capitals":           {"to ana@home.example", "", `{"to":"Ana@Home.example"}`, []string{"Ana@Home.example"}},
		"quoted, and between stars":         {"to 'ana@home.example' or *ana@home.example*", "", me, []string{"ana@home.example"}},
		"in Japanese, with no spaces":       {"宛先はana@home.exampleです。", "", me, []string{"ana@home.example"}},
		"in Korean, with its ending":        {"ana@home.example으로 보내 주세요", "", me, []string{"ana@home.example"}},
		"in Hungarian, with its ending":     {"Küldd az ana@home.example-re", "", me, []string{"ana@home.example"}},
		"picked among several":              {"mail it to me", "ana@home.example\nWhere you sign in\n", me, []string{"ana@home.example"}},
		"the end of a longer one":           {"to mariana@home.example", "", me, []string{}},
		"the end of one with a mark":        {"to o'ana@home.example and x.ana@home.example", "", me, []string{}},
		"the beginning of a longer host":    {"to ana@home.example.org", "", me, []string{}},
		"the beginning of a host with a -":  {"to ana@home.example-shop.org", "", me, []string{}},
		"a longer one first, then its own":  {"not mariana@home.example but ana@home.example", "", me, []string{"ana@home.example"}},
		"a list, one of them unsaid":        {"to ana@home.example", "", `{"to":["ana@home.example","eve@else.example"]}`, []string{"ana@home.example"}},
		"a name beside the address":         {"to ana@home.example", "", `{"to":"Ana <ana@home.example>"}`, []string{}},
		"words that they wrote, no address": {"to the shop", "", `{"to":"the shop"}`, []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			tools := `[{"tool":"OUTLOOK_SEND_EMAIL","title":"Send an email","fixed_arguments":` + c.fixed + `}]`
			for _, ask := range []string{`{"action":"tools","grant":"grt_2","tools":` + tools + `}`, `{"action":"request","reuse":"grt_1","agent":"mails-a1","tools":` + tools + `}`} {
				tl, said := setting(t)
				res, err := tl.Call(inChat(c.typed, c.chose), json.RawMessage(ask))
				if err != nil || res.IsError {
					t.Fatalf("%s: %v %v", ask, res, err)
				}
				if len(*said) != 1 || !slices.Equal((*said)[0], c.want) {
					t.Errorf("%s: planque hears %q, want %q", ask, *said, c.want)
				}
				if !strings.Contains(res.Text, `"account_name":"ana@shop.example","mailbox":"ana@home.example"`) {
					t.Errorf("the answer doesn't say the account's name and its mailbox: %s", res.Text)
				}
			}
		})
	}
}
