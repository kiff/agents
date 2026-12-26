package show_test

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/agents/tool/show"
)

func card(t *testing.T, raw string) show.Component {
	t.Helper()
	c, err := show.Parse(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Each answerable card takes its own answer, checked against the card, and
// gives back the owner's choice as the card showed it.
func TestACardsAnswerIsCheckedAgainstTheCard(t *testing.T) {
	confirm := card(t, `{"type":"confirm","id":"which","text":"Which account?","options":[{"value":"live","label":"Live"},{"value":"test","label":"Test mode"}]}`)
	questions := card(t, `{"type":"questions","id":"limits","text":"Limits","questions":[`+
		`{"id":"mode","text":"Mode?","options":[{"value":"test","label":"Test mode"},{"value":"live","label":"Live"}]},`+
		`{"id":"days","text":"Days?","multi":true,"options":[{"value":"mon","label":"Monday"},{"value":"tue","label":"Tuesday"}]},`+
		`{"id":"cap","text":"How much?","options":[{"value":"100","label":"100 €"},{"value":"200","label":"200 €"}]}]}`)
	approval := card(t, `{"type":"approval","id":"connect-stripe","grant":"grt_1"}`)
	signIn := card(t, `{"type":"sign_in","id":"stripe","grant":"grt_1","service":"mcp.stripe.com","no":"Later"}`)
	for _, c := range []struct {
		card   show.Component
		answer string
		words  string
	}{
		{confirm, `"test"`, "Test mode"},
		{questions, `{"mode":{"value":"test"},"days":{"values":["mon","tue"]},"cap":{"own":"300 € on weekdays"}}`, "Test mode · Monday, Tuesday · In your words: “300 € on weekdays”"},
		{approval, `"approved"`, "Approved"},
		{approval, `"declined"`, "Declined"},
		{approval, `"failed: the phone couldn't sign"`, "Approve · it didn't go through: the phone couldn't sign"},
		{approval, `"already approved: Stripe is connected and its Card is confirmed"`, "Already approved"},
		{signIn, `"signed in"`, "Signed in"},
		{signIn, `"not now"`, "Later"},
	} {
		got, err := show.Answer(c.card, json.RawMessage(c.answer))
		if err != nil || got.Words != c.words || string(got.Answer) != c.answer {
			t.Errorf("%s %s: %+v, %v; want words %q", c.card.Type, c.answer, got, err, c.words)
		}
	}
	for _, c := range []struct {
		card   show.Component
		answer string
		why    string
	}{
		{confirm, `"staging"`, "isn't one of the card's options"},
		{confirm, `["test"]`, "is a string"},
		{questions, `{"mode":{"value":"test"},"days":{"values":["mon"]}}`, `question "cap" isn't answered`},
		{questions, `{"mode":{"value":"test"},"days":{"value":"mon"},"cap":{"own":"x"},"extra":{"own":"y"}}`, `no question "extra"`},
		{questions, `{"mode":{"values":["test"]},"days":{"values":["mon"]},"cap":{"own":"x"}}`, "only when it's multi"},
		{questions, `{"mode":{"value":"test","own":"x"},"days":{"values":["mon"]},"cap":{"own":"x"}}`, "one of value, values or own"},
		{questions, `{"mode":{"value":"prod"},"days":{"values":["mon"]},"cap":{"own":"x"}}`, `isn't one of question "mode"'s options`},
		{approval, `"yes"`, `"approved", "declined", "already approved: <why>" or "failed: <why>"`},
		{approval, `"failed:"`, "followed by why"},
		{approval, `"already approved:"`, "followed by why"},
		{signIn, `"approved"`, `"signed in", "not now" or "failed: <why>"`},
		{card(t, `{"type":"notice","id":"n","tone":"info","text":"Hi"}`), `"ok"`, "isn't answered"},
	} {
		if _, err := show.Answer(c.card, json.RawMessage(c.answer)); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s %s: %v; want it refused with %q", c.card.Type, c.answer, err, c.why)
		}
	}
}

// An answerable card makes the run wait for its answer; the others don't.
func TestOnlyAnAnswerableCardWaits(t *testing.T) {
	for raw, waits := range map[string]bool{
		`{"type":"confirm","id":"which","text":"Which?","options":[{"value":"a","label":"A"},{"value":"b","label":"B"}]}`: true,
		`{"type":"approval","id":"connect","grant":"grt_1"}`:                                                              true,
		`{"type":"notice","id":"n","tone":"info","text":"Done."}`:                                                         false,
		`{"type":"steps","id":"plan","steps":[{"label":"Look","status":"active"}]}`:                                       false,
	} {
		res, err := show.Tool{}.Call(t.Context(), json.RawMessage(raw))
		if err != nil || res.IsError || res.Waits() != waits {
			t.Errorf("%s: %+v, %v; want waits %v", raw, res, err, waits)
		}
	}
}

// A result waits for what came of the hand-over, and its answer is typed:
// the new taf's id for a new taf, the new version for an improvement, or why
// neither was made. Its words say which, never the model's guess.
func TestAResultIsAnsweredWithWhatCameOfIt(t *testing.T) {
	newTaf := card(t, `{"type":"result","id":"done","text":"Refunds is ready.","taf":{"agent":"refunds","name":"Refunds","draft":"drf_1","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created","first":"all"}}}`)
	improves := card(t, `{"type":"result","id":"v","text":"A new version.","taf":{"agent":"refunds","name":"Refunds","job":"refunds","improves":"taf_1","note":"asks first"}}`)
	approved := show.WithApproved(t.Context(), func(d string) bool { return d == "drf_1" })
	res, err := show.Tool{}.Call(approved, json.RawMessage(`{"type":"result","id":"done","text":"Refunds is ready.","taf":{"agent":"refunds","name":"Refunds","draft":"drf_1","kickoff":"Work the refund queue.","cron":"*/30 * * * *","check":{"tool":"helpdesk_list_open","items":"data","cursor":"created","first":"all"}}}`))
	if err != nil || !res.Waits() || !strings.Contains(res.Text, "what came of the hand-over") {
		t.Fatalf("a result: %+v, %v; want it to wait for the hand-over", res, err)
	}
	for _, c := range []struct {
		card   show.Component
		answer string
		words  string
	}{
		{newTaf, `{"taf_id":"taf_9"}`, "Refunds is set up"},
		{newTaf, `{"taf_id":"taf_9","check":"the read answered with an error"}`, "Refunds is set up, but its first check couldn't read its work: the read answered with an error"},
		{newTaf, `{"taf_id":"taf_9","waits_for_start":true}`, "Refunds is set up and waits for its person's Start"},
		{newTaf, `{"taf_id":"taf_9","check":"no access","waits_for_start":true}`, "Refunds is set up and waits for its person's Start, but its first check couldn't read its work: no access"},
		{newTaf, `{"taf_id":"taf_9","look":"its app answered with data[]: amount (number)"}`, "Refunds is set up"},
		{improves, `{"version":3}`, "Version 3 of Refunds is ready to try"},
		{improves, `{"version":3,"hours":"When it works: Every Friday at 18:00."}`, "Version 3 of Refunds is ready to try"},
		{newTaf, `{"failed":"the name is taken"}`, "It didn't go through: the name is taken"},
	} {
		got, err := show.Answer(c.card, json.RawMessage(c.answer))
		if err != nil || got.Words != c.words || string(got.Answer) != c.answer {
			t.Errorf("%s: %+v, %v; want words %q", c.answer, got, err, c.words)
		}
	}
	for _, c := range []struct {
		card   show.Component
		answer string
		why    string
	}{
		{newTaf, `"done"`, `{"taf_id": "…"}`},
		{newTaf, `{}`, "exactly one"},
		{newTaf, `{"taf_id":"taf_9","hours":"Every Friday"}`, "hours goes only with version"},
		{improves, `{"version":3,"hours":" "}`, "hours says when it works"},
		{newTaf, `{"taf_id":"taf_9","failed":"x"}`, "exactly one"},
		{newTaf, `{"taf_id":"taf_9","by":"me"}`, `{"taf_id": "…"}`},
		{newTaf, `{"failed":"taken","check":"x"}`, "check goes only with taf_id"},
		{newTaf, `{"taf_id":"taf_9","check":"  "}`, "check says why"},
		{improves, `{"version":3,"check":"x"}`, "check goes only with taf_id"},
		{improves, `{"version":3,"waits_for_start":true}`, "waits_for_start goes only with taf_id"},
		{newTaf, `{"failed":"taken","look":"x"}`, "look goes only with taf_id"},
		{improves, `{"version":3,"look":"x"}`, "look goes only with taf_id"},
		{newTaf, `{"taf_id":"taf_9","look":"  "}`, "look says what"},
		{newTaf, `{"taf_id":"taf_9","look":"` + strings.Repeat("x", show.MaxOwn+1) + `"}`, "look says what"},
		{newTaf, `{"version":2}`, "sets up a new taf"},
		{improves, `{"taf_id":"taf_9"}`, "improves a taf"},
		{improves, `{"version":-1}`, "from 1"},
		{newTaf, `{"failed":"  "}`, "failed says why"},
	} {
		if _, err := show.Answer(c.card, json.RawMessage(c.answer)); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v; want it refused with %q", c.answer, err, c.why)
		}
	}
}

// A Start card carries the taf and one line; its two options are tafs' own,
// kept on the card, so its answer is read as any confirm's.
func TestAStartCardHasTafsOwnOptions(t *testing.T) {
	r := call(t, `{"type":"confirm","id":"go","text":"Ready when you are.","starts":"taf-0123456789abcdef0123"}`)
	if r.IsError || !r.Waits() {
		t.Fatalf("shown: %+v", r)
	}
	for _, own := range []string{`"starts":"taf-0123456789abcdef0123"`, `"options":[{"value":"start","label":"Start"},{"value":"later","label":"Not now"}]`} {
		if !strings.Contains(string(r.Component), own) {
			t.Errorf("shown %s, want %s", r.Component, own)
		}
	}
	c := card(t, `{"type":"confirm","id":"go","text":"Ready when you are.","starts":"taf-0123456789abcdef0123","options":[{"value":"start","label":"Start"},{"value":"later","label":"Not now"}]}`)
	for answer, words := range map[string]string{`"start"`: "Start", `"later"`: "Not now"} {
		if got, err := show.Answer(c, json.RawMessage(answer)); err != nil || got.Words != words {
			t.Errorf("%s: %+v, %v; want %q", answer, got, err, words)
		}
	}
	for in, why := range map[string]string{
		`{"type":"confirm","id":"go","text":"Go?","starts":"taf-1","options":[{"value":"yes","label":"Go"},{"value":"no","label":"No"}]}`:                    "takes no options",
		`{"type":"confirm","id":"go","text":"Go?","starts":"taf-1","agrees":"rules","options":[{"value":"agree","label":"Go"},{"value":"no","label":"No"}]}`: "agrees to no rules",
		`{"type":"confirm","id":"go","text":"Go?","starts":"the refunds taf"}`:                                                                               "starts is the tafs id",
		`{"type":"notice","id":"go","tone":"info","text":"Go?","starts":"taf-1"}`:                                                                            `no field "starts"`,
		`{"type":"confirm","id":"go","text":"Go?"}`:                                                                                                          "2 to 4",
	} {
		if r := call(t, in); !r.IsError || !strings.Contains(r.Text, why) {
			t.Errorf("%s: %+v; want it refused with %q", in, r, why)
		}
	}
}

// A drive card (kiff/tafs#544) asks to drive the app for one request, named
// in the owner's words. The run waits for it; tafs cloud answers it approved
// only once the approval key signed, and the owner may decline it.
func TestADriveCardWaitsForTheOwnersApproval(t *testing.T) {
	res, err := show.Tool{}.Call(t.Context(), json.RawMessage(`{"type":"drive","id":"d1","text":"Run Chargebacks"}`))
	if err != nil || res.IsError || !res.Waits() {
		t.Fatalf("drive card = %+v, %v", res, err)
	}
	if _, err := show.Parse(json.RawMessage(`{"type":"drive","id":"d1"}`)); err == nil {
		t.Fatal("a drive card with no request was taken")
	}
	if _, err := show.Parse(json.RawMessage(`{"type":"drive","id":"d1","text":"x","grant":"g_1"}`)); err == nil {
		t.Fatal("a drive card took a field it doesn't have")
	}
	c := card(t, `{"type":"drive","id":"d1","text":"Run Chargebacks"}`)
	for answer, words := range map[string]string{`"approved: the drive is on"`: "Approved", `"declined"`: "Not now"} {
		got, err := show.Answer(c, json.RawMessage(answer))
		if err != nil || got.Words != words {
			t.Errorf("%s: %+v, %v", answer, got, err)
		}
	}
	for _, bad := range []string{`"approved"`, `"yes"`, `{"approved":true}`} {
		if _, err := show.Answer(c, json.RawMessage(bad)); err == nil || !strings.Contains(err.Error(), "drive") {
			t.Errorf("%s was taken: %v", bad, err)
		}
	}
}

// A tag of the model's format never reaches the owner on a card: Coach's own
// words on it (its text, a question, an option) are cleaned before it's recorded
// and shown, and its values are left alone (Eval 42141761407; #345).
func TestACardCarriesNoLeakedTag(t *testing.T) {
	tag := "antml:final_answer_dialog "
	raw := `{"type":"questions","id":"setup","text":"` + tag + `Para preparar Reembolsos necesito saber esto:","questions":[` +
		`{"id":"modo","text":"` + tag + `¿Modo de prueba o real?","options":[{"value":"test","label":"` + tag + `Prueba (recomendado para empezar)"},{"value":"live","label":"Real"}]}]}`
	res, err := show.Tool{}.Call(t.Context(), json.RawMessage(raw))
	if err != nil || res.IsError {
		t.Fatalf("%+v, %v", res, err)
	}
	var shown show.Component
	if err := json.Unmarshal(res.Component, &shown); err != nil {
		t.Fatal(err)
	}
	q := shown.Questions[0]
	if shown.Text != "Para preparar Reembolsos necesito saber esto:" || q.Text != "¿Modo de prueba o real?" || q.Options[0].Label != "Prueba (recomendado para empezar)" {
		t.Fatalf("shown %q / %q / %q", shown.Text, q.Text, q.Options[0].Label)
	}
	if q.Options[0].Value != "test" || strings.Contains(string(res.Component), "antml") {
		t.Fatalf("the component: %s", res.Component)
	}

	// The server answers from the card's input, parsed again: the words recorded
	// with the owner's answer are the ones the owner saw.
	again, err := show.Parse(json.RawMessage(raw))
	if err != nil {
		t.Fatal(err)
	}
	answered, err := show.Answer(again, json.RawMessage(`{"modo":{"value":"test"}}`))
	if err != nil || strings.Contains(answered.Words, "antml") || !strings.Contains(answered.Words, "Prueba (recomendado para empezar)") {
		t.Fatalf("answered %q, %v", answered.Words, err)
	}

	// A label that was only a tag is empty once cleaned, and refused as such.
	onlyTag := `{"type":"confirm","id":"go","text":"Seguimos?","options":[{"value":"yes","label":"` + tag + `"},{"value":"no","label":"No"}]}`
	if res, _ := (show.Tool{}).Call(t.Context(), json.RawMessage(onlyTag)); !res.IsError {
		t.Fatalf("a label that was only a tag passed: %s", res.Component)
	}
}

// A taf's question is answered by one of its options, which goes on as the
// person's own words (Wrote), never as data the run reads as a result. One
// with no options takes only the person's own words, as a message: no
// answer here. Anything else is refused.
func TestAQuestionsAnswerIsThePersonsOwnWords(t *testing.T) {
	c := card(t, `{"type":"ask_owner","id":"size","text":"Which size?","options":[{"value":"m","label":"Medium"},{"value":"l","label":"Large"}]}`)
	got, err := show.Answer(c, json.RawMessage(`"l"`))
	if err != nil || got.Wrote != "Large" || got.Words != "Large" || string(got.Answer) != "null" {
		t.Fatalf("answered %+v, %v; want Large in the person's own words", got, err)
	}
	for _, a := range []string{`"xl"`, `{"value":"l"}`, `"Large"`} {
		if _, err := show.Answer(c, json.RawMessage(a)); err == nil {
			t.Errorf("answered with %s", a)
		}
	}
	open := card(t, `{"type":"ask_owner","id":"note","text":"What should the note say?"}`)
	if _, err := show.Answer(open, json.RawMessage(`"anything"`)); err == nil {
		t.Error("a question with no options took an answer: its answer is a message")
	}
}

// The answers a card takes are one list with tafs cloud's (kiff/tafs contracts/card-answers.json, the same file): each one on
// it is taken, and nothing else is. 23 Dec: tafs cloud put a sentence after "approved", its own test's stand-in took it, and
// here it was refused, so the person's yes was lost.
func TestTheAnswersTakenAreTheListTafsCloudSends(t *testing.T) {
	types, whyMax := cardAnswers(t)
	if whyMax != show.MaxOwn {
		t.Fatalf("the list's room for a reason is %d, and here it's %d", whyMax, show.MaxOwn)
	}
	takes := func(card, answer string) bool {
		raw, _ := json.Marshal(answer)
		_, err := show.Answer(show.Component{Type: card}, raw)
		return err == nil
	}
	everyWord, everyWhy := []string{"", "yes"}, []string{}
	for _, a := range types {
		everyWord, everyWhy = append(everyWord, a.Alone...), append(everyWhy, a.WithWhy...)
	}
	for card, a := range types {
		for _, w := range everyWord {
			if got, want := takes(card, w), slices.Contains(a.Alone, w); got != want {
				t.Errorf("%s: %q taken %v, and the list says %v", card, w, got, want)
			}
			if w != "" && takes(card, w+"; and more") {
				t.Errorf("%s: %q was taken with more after it", card, w)
			}
		}
		for _, w := range everyWhy {
			on := slices.Contains(a.WithWhy, w)
			if takes(card, w+" "+strings.Repeat("é", whyMax)) != on || takes(card, w+" "+strings.Repeat("é", whyMax+1)) || takes(card, w) {
				t.Errorf("%s: %q isn't taken as the list says", card, w)
			}
		}
	}
}

// answers are a card type's in testdata/card-answers.json.
type answers struct {
	Alone   []string `json:"alone"`
	WithWhy []string `json:"with_why"`
}

// cardAnswers is testdata/card-answers.json: each type's answers, and the most characters a reason takes.
func cardAnswers(t *testing.T) (map[string]answers, int) {
	t.Helper()
	b, err := os.ReadFile("testdata/card-answers.json")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		About    string  `json:"about"`
		WhyMax   int     `json:"why_max"`
		Approval answers `json:"approval"`
		SignIn   answers `json:"sign_in"`
		Drive    answers `json:"drive"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		t.Fatal(err)
	}
	return map[string]answers{"approval": list.Approval, "sign_in": list.SignIn, "drive": list.Drive}, list.WhyMax
}
