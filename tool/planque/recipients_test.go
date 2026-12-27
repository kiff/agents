package planque_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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

// Invariant: planque hears that the person gave an address, and never which; the agent hears which, and only where it left it open
// Category: truth
// Attack: the person names one address, and their taf is set up to write to anyone with nobody told
// Refused: planque's refusal comes back with the address the person gave, and the reason goes where the agent gives one
func TestWhoAMailReachesIsSaidWhereThePersonGaveAnAddress(t *testing.T) {
	const words = "outlook_send_email may write to anyone. Fix to, or say why in open_to"
	for name, c := range map[string]struct {
		typed, chose, open string
		gave               bool
		named              string
	}{
		"nothing given":              {"mail it to me", "", "", false, ""},
		"typed":                      {"Mail it to Ana@Home.example.", "", "", true, "ana@home.example"},
		"in Japanese, with no space": {"宛先はana@home.exampleです。", "", "", true, "ana@home.example"},
		"picked":                     {"mail it", "ana@home.example", "", true, "ana@home.example"},
		"two, one of them twice":     {"to ana@home.example and bo@home.example, ana@home.example first", "", "", true, "ana@home.example, bo@home.example"},
		"a part of a longer one":     {"to jürgen@home.example", "", "", false, ""},
		"a name at a place, no mail": {"ask @ana at home.example", "", "", false, ""},
		"open, and why":              {"each new customer, and a copy to ana@home.example", "", `,"open_to":{"outlook_send_email":"each new customer"}`, true, "ana@home.example"},
	} {
		for _, in := range []string{
			`{"action":"tools","grant":"grt_1","tools":[{"tool":"outlook_send_email","title":"Send"}]` + c.open + `}`,
			`{"action":"request","reuse":"grt_9","agent":"mail-k7q3x9xz","tools":[{"tool":"outlook_send_email","title":"Send"}]` + c.open + `}`,
		} {
			t.Run(name, func(t *testing.T) {
				var set map[string]json.RawMessage
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.Path, "/tools") {
						_ = json.NewDecoder(r.Body).Decode(&set)
						w.WriteHeader(http.StatusBadRequest)
						_ = json.NewEncoder(w).Encode(map[string]string{"error": words, "code": "recipient_open_unsaid"})
						return
					}
					_, _ = w.Write([]byte(`{"id":"grt_9","status":"listed","entry":"connector:composio:outlook"}`))
				}))
				defer srv.Close()
				res, err := planque.New(srv.URL, "tnt_1", "k_setup", nil).Call(inChat(c.typed, c.chose), json.RawMessage(in))
				if err != nil || !res.IsError {
					t.Fatalf("%v %+v", err, res)
				}
				if got := string(set["gave_address"]); got != strconv.FormatBool(c.gave) {
					t.Errorf("gave_address is %s", got)
				}
				if all, _ := json.Marshal(set); strings.Contains(string(all), "@") {
					t.Errorf("planque is told which address: %s", all)
				}
				if got := string(set["open_to"]); (got == `{"outlook_send_email":"each new customer"}`) != (c.open != "") {
					t.Errorf("open_to is %q", got)
				}
				if says := strings.Contains(res.Text, "What the person gave in this chat: "+c.named+"."); says != (c.named != "") {
					t.Errorf("want %q named: %s", c.named, res.Text)
				}
			})
		}
	}
}
