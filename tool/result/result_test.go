package result

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/kiff/agents/files"
)

type kept struct {
	got     []files.Delivery
	session string
	err     error
}

func (k *kept) Deliver(_ context.Context, tenant, agent, run, session string, d files.Delivery) (files.File, error) {
	if k.err != nil {
		return files.File{}, k.err
	}
	k.got = append(k.got, d)
	k.session = session
	return files.File{ID: "f1", Name: files.Name(d.Name, d.MediaType), MediaType: d.MediaType, Size: int64(len(d.Content))}, nil
}

func call(t *testing.T, tl *Tool, in string) (Kept, string, bool) {
	t.Helper()
	r, err := tl.Call(context.Background(), json.RawMessage(in))
	if err != nil {
		t.Fatal(err)
	}
	var k Kept
	if len(r.TafResult) > 0 {
		if err := json.Unmarshal(r.TafResult, &k); err != nil {
			t.Fatal(err)
		}
	}
	return k, r.Text, r.IsError
}

func session(context.Context, string, string) (string, error) { return "s1", nil }

func TestASummaryIsKeptAsPlainTextForTheCard(t *testing.T) {
	tl := New(&kept{}, "t", "a", "r", session)
	k, text, isErr := call(t, tl, `{"kind":"summary","title":"Refund request\nfrom Acme",`+
		`"spoken":{"short":"One email, from Acme.\u202e","more":"She attached two photos."},`+
		`"body":{"text":"Ana asks for a refund.\u0007","fields":[{"label":"From","value":"Ana Lind"}]}}`)
	if isErr {
		t.Fatal(text)
	}
	if k.Kind != "summary" || k.Title != "Refund request from Acme" || k.Spoken.Short != "One email, from Acme." || k.Body.Text != "Ana asks for a refund." {
		t.Fatalf("kept %+v", k)
	}
	if len(k.Body.Fields) != 1 || k.Body.Fields[0] != (Field{"From", "Ana Lind"}) || k.File != nil {
		t.Fatalf("kept %+v", k)
	}
	if !strings.Contains(text, "card") || !strings.Contains(text, "nothing outside") {
		t.Fatalf("text %q", text)
	}
}

func TestEachKindKeepsOnlyItsOwnBody(t *testing.T) {
	tl := New(&kept{}, "t", "a", "r", session)
	for _, in := range []string{
		`{"kind":"list","title":"x","spoken":{"short":"x"},"body":{"items":["a"],"text":"b"}}`,
		`{"kind":"table","title":"x","spoken":{"short":"x"},"body":{"columns":["a"],"rows":[["1"]],"items":["b"]}}`,
		`{"kind":"summary","title":"x","spoken":{"short":"x"},"body":{"text":"a","rows":[["1"]]}}`,
		`{"kind":"table","title":"x","spoken":{"short":"x"},"body":{"columns":["a","b"],"rows":[["1"]]}}`,
		`{"kind":"chart","title":"x","spoken":{"short":"x"},"body":{"text":"a"}}`,
		`{"kind":"summary","title":"x","spoken":{"short":"x"},"body":{"text":"a"},"link":"https://example.com"}`,
		`{"kind":"summary","title":"x","spoken":{"short":"x"},"body":{}}`,
	} {
		if _, text, isErr := call(t, tl, in); !isErr {
			t.Errorf("%s kept, %q", in, text)
		}
	}
}

func TestTheWordsAreCheckedAgainstTheirCaps(t *testing.T) {
	tl := New(&kept{}, "t", "a", "r", session)
	body := `"body":{"text":"a"}`
	for _, in := range []string{
		fmt.Sprintf(`{"kind":"summary","title":%q,"spoken":{"short":"x"},%s}`, strings.Repeat("t", MaxTitle+1), body),
		fmt.Sprintf(`{"kind":"summary","title":"x","spoken":{"short":%q},%s}`, strings.Repeat("s", MaxShort+1), body),
		fmt.Sprintf(`{"kind":"summary","title":"x","spoken":{"short":"x","more":%q},%s}`, strings.Repeat("m", MaxMore+1), body),
		fmt.Sprintf(`{"kind":"summary","title":" ","spoken":{"short":"x"},%s}`, body),
		fmt.Sprintf(`{"kind":"summary","title":"x","spoken":{"short":"\u200b"},%s}`, body),
	} {
		if _, text, isErr := call(t, tl, in); !isErr {
			t.Errorf("kept past a cap: %.80s, %q", in, text)
		}
	}
	k, text, isErr := call(t, tl, fmt.Sprintf(`{"kind":"summary","title":%q,"spoken":{"short":%q,"more":%q},%s}`,
		strings.Repeat("t", MaxTitle), strings.Repeat("s", MaxShort), strings.Repeat("m", MaxMore), body))
	if isErr || k.Kind != "summary" {
		t.Fatalf("at the caps: %q", text)
	}
}

func TestAListPastWhatACardHoldsIsKeptAsAFile(t *testing.T) {
	fs := &kept{}
	tl := New(fs, "t", "a", "r", session)
	items := make([]string, MaxItems)
	for i := range items {
		items[i] = fmt.Sprintf("email %d", i+1)
	}
	in := func(items []string) string {
		b, _ := json.Marshal(map[string]any{"kind": "list", "title": "This week's mail", "spoken": map[string]string{"short": "Fifty emails."}, "body": map[string]any{"items": items}})
		return string(b)
	}
	k, _, isErr := call(t, tl, in(items))
	if isErr || k.Kind != "list" || len(k.Body.Items) != MaxItems || len(fs.got) != 0 {
		t.Fatalf("%d items: %+v, files %d", MaxItems, k, len(fs.got))
	}
	k, text, isErr := call(t, tl, in(append(items, "one more")))
	if isErr {
		t.Fatal(text)
	}
	if k.Kind != "file" || k.Of != "list" || k.Body != nil || k.File == nil || k.File.ID != "f1" || k.File.Type != "text/plain" {
		t.Fatalf("kept %+v", k)
	}
	if k.Title != "This week's mail" || k.Spoken.Short != "Fifty emails." {
		t.Fatalf("the card keeps its title and words: %+v", k)
	}
	if len(fs.got) != 1 || fs.session != "s1" || !strings.HasPrefix(fs.got[0].Content, "email 1\nemail 2\n") || !strings.HasSuffix(fs.got[0].Content, "one more\n") {
		t.Fatalf("file %+v in %q", fs.got, fs.session)
	}
	if !strings.Contains(text, "Files") {
		t.Fatalf("text %q", text)
	}
}

func TestATablePastTwentyRowsIsACSVFile(t *testing.T) {
	fs := &kept{}
	tl := New(fs, "t", "a", "r", session)
	rows := [][]string{}
	for i := range MaxRows + 1 {
		rows = append(rows, []string{fmt.Sprintf("Refund %d", i+1), "89,00 €", `said "now"`})
	}
	b, _ := json.Marshal(map[string]any{"kind": "table", "title": "Refunds", "spoken": map[string]string{"short": "21 refunds."},
		"body": map[string]any{"columns": []string{"What", "Amount", "Note"}, "rows": rows}})
	k, text, isErr := call(t, tl, string(b))
	if isErr || k.Kind != "file" || k.Of != "table" || k.File.Type != "text/csv" {
		t.Fatalf("%q %+v", text, k)
	}
	c := fs.got[0].Content
	if !strings.HasPrefix(c, "What,Amount,Note\r\nRefund 1,\"89,00 €\",\"said \"\"now\"\"\"\r\n") {
		t.Fatalf("csv %q", c[:80])
	}
}

func TestALongSummaryIsAFileAndAShortOneIsNot(t *testing.T) {
	fs := &kept{}
	tl := New(fs, "t", "a", "r", session)
	in := func(n int) string {
		b, _ := json.Marshal(map[string]any{"kind": "summary", "title": "Report", "spoken": map[string]string{"short": "A report."}, "body": map[string]any{"text": strings.Repeat("é", n)}})
		return string(b)
	}
	if k, _, _ := call(t, tl, in(MaxText)); k.Kind != "summary" {
		t.Fatalf("%d characters: %+v", MaxText, k.Kind)
	}
	if k, _, _ := call(t, tl, in(MaxText+1)); k.Kind != "file" || k.Of != "summary" {
		t.Fatalf("%d characters: %+v", MaxText+1, k.Kind)
	}
}

func TestWithNoFilesALongResultIsRefusedSoTheRunShortensIt(t *testing.T) {
	tl := New(nil, "t", "a", "r", session)
	items := make([]string, MaxItems+1)
	for i := range items {
		items[i] = "x"
	}
	b, _ := json.Marshal(map[string]any{"kind": "list", "title": "x", "spoken": map[string]string{"short": "x"}, "body": map[string]any{"items": items}})
	if _, text, isErr := call(t, tl, string(b)); !isErr || !strings.Contains(text, "shorten") {
		t.Fatalf("%q", text)
	}
	if strings.Contains(tl.Spec().Description, "Files") {
		t.Fatal("with no files, the tool never says a result goes to Files")
	}
}

func TestAFileTheStoreRefusesIsTheRunsToFix(t *testing.T) {
	tl := New(&kept{err: fmt.Errorf("%w: a run delivers at most 5 files", files.ErrInvalid)}, "t", "a", "r", session)
	items := make([]string, MaxItems+1)
	for i := range items {
		items[i] = "x"
	}
	b, _ := json.Marshal(map[string]any{"kind": "list", "title": "x", "spoken": map[string]string{"short": "x"}, "body": map[string]any{"items": items}})
	if _, text, isErr := call(t, tl, string(b)); !isErr || !strings.Contains(text, "at most 5") {
		t.Fatalf("%q", text)
	}
}

func TestTheJoinersWordsNeedAreKept(t *testing.T) {
	for _, w := range []string{"\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", "\u0915\u094d\u200d\u0937", "\U0001F469\u200d\U0001F4BB team"} {
		if got := Plain(w); got != w {
			t.Errorf("Plain(%q) = %q", w, got)
		}
	}
	if got := Plain("a\u200bb\u202ec\u2066d\ufffde"); got != "abcde" {
		t.Errorf("got %q", got)
	}
}

func TestAListOrATableIsLongByItsCharactersToo(t *testing.T) {
	item := strings.Repeat("é", MaxItem)
	list := func(n int) Body {
		items := make([]string, n)
		for i := range items {
			items[i] = item
		}
		return Body{Items: items}
	}
	if Long("list", list(MaxText/MaxItem)) {
		t.Fatalf("%d items of %d characters is a card", MaxText/MaxItem, MaxItem)
	}
	if !Long("list", list(MaxText/MaxItem+1)) {
		t.Fatalf("%d items of %d characters is past a card", MaxText/MaxItem+1, MaxItem)
	}
	row := func(cells int) []string {
		r := make([]string, cells)
		for i := range r {
			r[i] = strings.Repeat("x", MaxCell)
		}
		return r
	}
	short := Body{Columns: []string{"a", "b"}, Rows: [][]string{row(2), row(2)}}
	if Long("table", short) {
		t.Fatal("a small table is a card")
	}
	wide := Body{Columns: []string{"a"}, Rows: [][]string{}}
	for range MaxText/MaxCell + 1 {
		wide.Rows = append(wide.Rows, row(1))
	}
	if len(wide.Rows) > MaxRows || !Long("table", wide) {
		t.Fatalf("%d rows past %d characters is past a card", len(wide.Rows), MaxText)
	}
	fs := &kept{}
	tl := New(fs, "t", "a", "r", session)
	b, _ := json.Marshal(map[string]any{"kind": "list", "title": "Long", "spoken": map[string]string{"short": "Eleven long items."}, "body": map[string]any{"items": list(MaxText/MaxItem + 1).Items}})
	if k, text, isErr := call(t, tl, string(b)); isErr || k.Kind != "file" || k.Of != "list" || len(fs.got) != 1 {
		t.Fatalf("%q %+v", text, k)
	}
}

// The characters that draw nothing and can carry words no person sees go,
// as tafs cloud's do: the deprecated shaping controls U+206A to U+206F and
// the whole tag block U+E0000 to U+E007F, its unassigned code points too.
func TestTheShapingControlsAndTheTagBlockGo(t *testing.T) {
	hidden := []rune{0x206a, 0x206b, 0x206c, 0x206d, 0x206e, 0x206f, 0xe0000, 0xe0001, 0xe0002, 0xe001f, 0xe0020, 0xe0041, 0xe007f}
	for _, r := range hidden {
		if got := Plain("Ana" + string(r) + "Bell"); got != "AnaBell" {
			t.Errorf("U+%04X kept: %q", r, got)
		}
	}
}
