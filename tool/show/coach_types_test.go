package show

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Coach's description is cut where it turns to each card type, in order;
// a word that moves a cut is red here, and never a piece of it lost.
func TestEveryCutOfCoachsWordsIsFoundInOrder(t *testing.T) {
	all := coachSpec().Description
	pieces, types, ok := coachPieces(all)
	if !ok {
		t.Fatal("a cut of Coach's words isn't there, in order: say its new words in coachCuts")
	}
	if strings.Join(pieces, "") != all || len(pieces) != len(coachCuts)+1 || len(types) != len(pieces) || types[0] != nil {
		t.Fatalf("the pieces don't make Coach's words again: %d pieces", len(pieces))
	}
	for i, c := range coachCuts {
		if !strings.HasPrefix(pieces[i+1], c.at) {
			t.Errorf("piece %d starts %.30q, not %q", i+1, pieces[i+1], c.at)
		}
	}
}

// A Coach given no types, or every type, says what Coach has always said.
func TestACoachGivenEveryTypeSaysWhatItAlwaysSaid(t *testing.T) {
	was := New().Spec()
	if got := NewCoach().Spec(); got.Description != was.Description || string(got.InputSchema) != string(was.InputSchema) {
		t.Fatal("NewCoach with no types differs from New")
	}
	every := NewCoach(Types...).Spec()
	if every.Description != was.Description {
		t.Fatalf("every type's words lose something:\n%s\nwere\n%s", every.Description, was.Description)
	}
	if got, want := props(t, every.InputSchema), props(t, was.InputSchema); !slices.Equal(got, want) {
		t.Fatalf("every type's schema has %v, was %v", got, want)
	}
}

// The fresh Coach's base: four cards, and nothing of the others in its
// words or its schema; a card of another type is refused.
func TestACoachGivenFourCardsSaysThoseAlone(t *testing.T) {
	base := NewCoach("questions", "notice", "approval", "result")
	s := base.Spec()
	for _, gone := range []string{"steps {", "confirm {", "sign_in {", "knob {", "door {", "drive {", "a sign_in takes"} {
		if strings.Contains(s.Description, gone) {
			t.Errorf("the base still says %q", gone)
		}
	}
	for _, kept := range []string{"Show the owner a component", "notice {", "questions {", "approval {", "result {", "An approval takes no words", "A component grants nothing"} {
		if !strings.Contains(s.Description, kept) {
			t.Errorf("the base lost %q", kept)
		}
	}
	got := props(t, s.InputSchema)
	for _, gone := range []string{"steps", "options", "service", "no", "note", "taf_id", "version", "draft_id"} {
		if slices.Contains(got, gone) {
			t.Errorf("the base's schema still has %s", gone)
		}
	}
	for _, kept := range []string{"type", "id", "text", "rules", "change", "questions", "grant", "draft", "cron", "at_setup", "taf", "tools", "yes"} {
		if !slices.Contains(got, kept) {
			t.Errorf("the base's schema lost %s", kept)
		}
	}
	var schema struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(s.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if e := schema.Properties["type"].Enum; !slices.Equal(e, []string{"notice", "questions", "approval", "result"}) || !slices.Equal(schema.Required, []string{"type", "id"}) {
		t.Fatalf("type is %v, required %v", e, schema.Required)
	}
	r, err := base.Call(context.Background(), json.RawMessage(`{"type":"knob","id":"k1","taf_id":"t","version":2}`))
	if err != nil || !r.IsError || !strings.Contains(r.Text, "type must be one of questions, notice, approval, result") {
		t.Fatalf("a knob card to the base: %+v, %v", r, err)
	}
}

// A taf's own cards are as they were: NewCoach changes nothing of New's.
func TestATafsCardsAreAsTheyWere(t *testing.T) {
	if s := New(AskCoach).Spec(); !strings.Contains(s.Description, "ask_coach {id, text}") || strings.Contains(s.Description, "knob {") {
		t.Fatalf("a taf's show reads: %s", s.Description)
	}
}

func props(t *testing.T, schema json.RawMessage) []string {
	t.Helper()
	var top struct {
		Properties json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(schema, &top); err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(strings.NewReader(string(top.Properties)))
	if _, err := d.Token(); err != nil {
		t.Fatal(err)
	}
	var out []string
	for d.More() {
		k, err := d.Token()
		if err != nil {
			t.Fatal(err)
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, k.(string))
	}
	return out
}

// A field a card type takes, that Coach's schema offers, is in the schema of every Coach given that type, whatever else it's
// given: an approval carries its taf and its tools with no result beside it.
func TestEachGivenTypesFieldsAreInItsSchema(t *testing.T) {
	all := props(t, New().Spec().InputSchema)
	for _, typ := range Types {
		got := props(t, NewCoach(typ).Spec().InputSchema)
		for _, f := range fields[typ] {
			if slices.Contains(all, f) && !slices.Contains(got, f) {
				t.Errorf("a Coach given %s alone has no %s", typ, f)
			}
		}
	}
}

// A Coach whose definition names its cards is told the base's words of them, written anew beside today's: its shapes and its
// refusals, shorter than today's cut of the same cards, and nothing of one of our tries in them. A type with no words written
// yet keeps today's cut, and so does every type given with it; today's Coach is told what it always was.
func TestACoachGivenItsCardsIsToldTheBasesWords(t *testing.T) {
	base := []string{"questions", "notice", "approval", "result"}
	got := NewCoach(base...).Spec().Description
	want, ok := baseDescription(base)
	if !ok || got != want {
		t.Fatalf("the four cards read:\n%s", got)
	}
	if cut := coachDescription(coachSpec().Description, base); len(got) >= len(cut) {
		t.Errorf("the base's words are %d characters, today's cut of the same cards %d", len(got), len(cut))
	}
	for _, never := range []string{"Stripe", "Gmail", "Wikipedia", "€", "$", "usual value", "Ask only", "never that it's working", "Face ID", "Touch ID"} {
		if strings.Contains(got, never) {
			t.Errorf("the base's words hold %q", never)
		}
	}
	for _, typ := range base {
		if !strings.Contains(got, typ+" {") {
			t.Errorf("the base's words leave out %s's shape", typ)
		}
	}
	if NewCoach("notice", "sign_in").Spec().Description != coachDescription(coachSpec().Description, []string{"notice", "sign_in"}) {
		t.Error("a type with no words written yet isn't told today's cut")
	}
	if NewCoach().Spec().Description != New().Spec().Description {
		t.Error("a Coach that names no cards isn't told what it always was")
	}
}

// The base's schema gives each description that said more than a shape or a refusal the base's words: every old text is
// found once, in its place, so a word of today's that moves is red here and never silently kept. The schema is still one,
// with the same properties; today's, and a cut with a type the base hasn't written, are as they were.
func TestTheBasesSchemaIsInTheBasesWords(t *testing.T) {
	base := []string{"questions", "notice", "approval", "result"}
	cut := coachSchema(coachSpec().InputSchema, base)
	got, n := baseSchema(cut)
	if n != len(baseSchemaWords) {
		t.Fatalf("%d of %d old texts were found in the base's schema: write the others again from today's", n, len(baseSchemaWords))
	}
	if string(NewCoach(base...).Spec().InputSchema) != string(got) {
		t.Fatal("a Coach given the four cards isn't given the base's schema")
	}
	var v map[string]any
	if err := json.Unmarshal(got, &v); err != nil {
		t.Fatalf("the base's schema isn't one: %v", err)
	}
	if !slices.Equal(props(t, got), props(t, cut)) {
		t.Errorf("the base's schema has %v, today's cut %v", props(t, got), props(t, cut))
	}
	for _, w := range baseSchemaWords {
		if strings.Contains(string(got), quoted(w.old)) || !strings.Contains(string(got), quoted(w.words)) {
			t.Errorf("%s keeps today's words", w.at)
		}
		if len(w.words) >= len(w.old) {
			t.Errorf("%s says more than it did", w.at)
		}
	}
	if len(got) >= len(cut) {
		t.Errorf("the base's schema is %d characters, today's cut %d", len(got), len(cut))
	}
	if string(New().Spec().InputSchema) != string(coachSpec().InputSchema) {
		t.Error("today's Coach isn't given today's schema")
	}
	withOther := []string{"notice", "sign_in"}
	if string(NewCoach(withOther...).Spec().InputSchema) != string(coachSchema(coachSpec().InputSchema, withOther)) {
		t.Error("a type the base hasn't written takes the base's schema")
	}
}

// ask_taf, Coach's card that opens one of the person's tafs' chats with their words in its box, is shown only by a Coach
// whose definition names it: one given every type, or none, says and shows what Coach always has.
func TestACoachShowsAskTafOnlyWhereItsNamed(t *testing.T) {
	ctx := context.Background()
	named := NewCoach("notice", AskTaf)
	s := named.Spec()
	if !strings.Contains(string(s.InputSchema), `"enum":["notice","ask_taf"]`) || !strings.Contains(string(s.InputSchema), `"taf_id"`) {
		t.Fatalf("its schema: %s", s.InputSchema)
	}
	r, err := named.Call(ctx, json.RawMessage(`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"Order 5 blue pens for the office"}`))
	if err != nil || r.IsError || r.State != "" || !strings.Contains(string(r.Component), `"taf_id":"taf_7Kq2"`) || !strings.Contains(string(r.Component), `"text":"Order 5 blue pens for the office"`) {
		t.Fatalf("ask_taf: %+v %v", r, err)
	}
	// Their own words pass whole: a second line, and an emoji with its variation selector.
	if r, _ := named.Call(ctx, json.RawMessage(`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"Order 5 blue pens\nand a stapler \u2764\ufe0f"}`)); r.IsError {
		t.Fatalf("the person's own words refused: %s", r.Text)
	}
	for _, in := range []string{
		`{"type":"ask_taf","id":"open","taf_id":"not a taf id!","text":"x"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"pens\u202eright to left"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"pens\u2066isolated\u2069"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"pens\rover the line"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"pens\u200bhidden"}`,
		`{"type":"ask_taf","id":"open","text":"x"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":""}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"` + strings.Repeat("x", MaxAsk+1) + `"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"x","title":"Pens"}`,
		`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"Order 5 blue pens\u200b\udb40\udc61"}`,
	} {
		if r, _ := named.Call(ctx, json.RawMessage(in)); !r.IsError {
			t.Errorf("shown: %s", in)
		}
	}
	// The base's words tell it, and only a Coach named with it.
	if !InBaseWords([]string{"questions", "notice", "approval", "result", AskTaf}) || !strings.Contains(NewCoach("notice", AskTaf).Spec().Description, "ask_taf {taf_id, text}") {
		t.Fatal("a Coach naming ask_taf isn't told it in the base's words")
	}
	for _, c := range []Tool{New(), NewCoach(), NewCoach(Types...)} {
		if r, _ := c.Call(ctx, json.RawMessage(`{"type":"ask_taf","id":"open","taf_id":"taf_7Kq2","text":"x"}`)); !r.IsError {
			t.Fatal("a Coach that doesn't name ask_taf showed it")
		}
		if s := c.Spec(); strings.Contains(s.Description, "ask_taf") || strings.Contains(string(s.InputSchema), "ask_taf") {
			t.Fatal("a Coach that doesn't name ask_taf is told of it")
		}
	}
}
