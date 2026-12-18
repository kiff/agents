package drafts

import (
	"encoding/json"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/kiff/cloud/contract"
)

// Table A: Coach's drafts tool says, and takes, only what KIFF's Card has.
// Each case reads KIFF's own types (contract.Card, by reflection) or its grammar
// (contract.CardGrammar), never a list copied here, so a field or value KIFF
// adds or drops turns these red until the tool follows. A4 (on_exceed's place)
// is TestOnExceedGoesOnTheCardNeverInALimit; the regression rows are at the end.

// cardLevels walks contract.Card and every struct it holds, by the JSON name of
// the field that reaches it ("" for the Card), and returns each level's fields.
func cardLevels() map[string][]reflect.StructField {
	levels := map[string][]reflect.StructField{}
	var walk func(path string, t reflect.Type)
	walk = func(path string, t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || t == reflect.TypeOf(time.Time{}) {
			return
		}
		if _, ok := levels[path]; ok {
			return
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			name := jsonName(f)
			if name == "" {
				continue
			}
			levels[path] = append(levels[path], f)
			walk(strings.TrimPrefix(path+"."+name, "."), f.Type)
		}
	}
	walk("", reflect.TypeOf(contract.Card{}))
	return levels
}

func jsonName(f reflect.StructField) string {
	if !f.IsExported() {
		return ""
	}
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	return name
}

// fullCard is a Card with every field KIFF's type has set, at every level: the
// zero value of each, a time as a time, one element in each list.
func fullCard(t reflect.Type) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t == reflect.TypeOf(time.Time{}):
		return "2026-12-18T00:00:00Z"
	case t.Kind() == reflect.Slice:
		return []any{fullCard(t.Elem())}
	case t.Kind() == reflect.Map:
		return map[string]any{}
	case t.Kind() == reflect.Struct:
		out := map[string]any{}
		for i := 0; i < t.NumField(); i++ {
			if name := jsonName(t.Field(i)); name != "" {
				out[name] = fullCard(t.Field(i).Type)
			}
		}
		return out
	}
	return reflect.Zero(t).Interface()
}

// at returns the object at a dotted level of a full Card (the first element of
// each list on the way).
func at(card map[string]any, path string) map[string]any {
	obj := card
	if path == "" {
		return obj
	}
	for _, step := range strings.Split(path, ".") {
		v := obj[step]
		if l, ok := v.([]any); ok {
			v = l[0]
		}
		obj = v.(map[string]any)
	}
	return obj
}

// A3: every field KIFF's Card has, at every level, is taken; a field it lacks,
// at any level, is refused before KIFF, in KIFF's words.
func TestA3TheDraftsToolTakesEveryKIFFFieldAndNoOther(t *testing.T) {
	card := fullCard(reflect.TypeOf(contract.Card{})).(map[string]any)
	raw, _ := json.Marshal([]any{card})
	if _, why := cardsOf(raw); why != "" {
		t.Fatalf("a Card with every field KIFF has was refused: %s", why)
	}
	levels := cardLevels()
	if len(levels) < 4 {
		t.Fatalf("KIFF's Card read as %d levels; the walk is broken", len(levels))
	}
	for path := range levels {
		card := fullCard(reflect.TypeOf(contract.Card{})).(map[string]any)
		at(card, path)["zz_not_kiff"] = 1
		raw, _ := json.Marshal([]any{card})
		if _, why := cardsOf(raw); !strings.Contains(why, `unknown field "zz_not_kiff"`) {
			t.Errorf("a field KIFF lacks, at %q, wasn't refused in KIFF's words: %q", path, why)
		}
	}
}

// proseWords are words the description writes in a field's position that are
// prose, not fields (", them," and the like). A new one is added here only after
// reading where it stands; a field KIFF doesn't have never goes here.
var proseWords = map[string]bool{"bounds": true, "count": true, "grant": true, "it": true, "limits": true, "them": true, "units": true, "ways": true}

// A1: every field the drafts tool's Card description names is a field of KIFF's
// Card at some level (run 21: a field taught where KIFF has no place for it).
func TestA1TheDraftsToolNamesOnlyKIFFsFields(t *testing.T) {
	known := map[string]bool{}
	for _, fields := range cardLevels() {
		for _, f := range fields {
			known[jsonName(f)] = true
		}
	}
	var unknown []string
	for _, key := range describedKeys(t) {
		if !known[key] && !proseWords[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		t.Errorf("the cards description names fields KIFF's Card doesn't have: %v", unknown)
	}
}

func cardsDescription(t *testing.T) string {
	t.Helper()
	var s struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal((&Tool{}).Spec().InputSchema, &s); err != nil {
		t.Fatal(err)
	}
	d := s.Properties["cards"].Description
	if d == "" {
		t.Fatal("the drafts tool has no cards description")
	}
	return d
}

func describedKeys(t *testing.T) []string {
	d := cardsDescription(t)
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{regexp.MustCompile(`([a-z][a-z_]+)\??:`), regexp.MustCompile(`[{,]\s*([a-z][a-z_]+)\??\s*[,}]`)} {
		for _, m := range re.FindAllStringSubmatch(d, -1) {
			seen[m[1]] = true
		}
	}
	var keys []string
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// A2: every window and every on_exceed the description names is one of KIFF's
// grammar, and each on_exceed of the grammar is named.
func TestA2TheDraftsToolNamesOnlyKIFFsValues(t *testing.T) {
	g := contract.CardGrammar()
	windows := map[string]bool{}
	for _, w := range g.Windows {
		windows[w.ID] = true
	}
	d := cardsDescription(t)
	for _, m := range regexp.MustCompile(`\\?"((?:calendar|rolling)_[a-z0-9]+|lifetime)\\?"`).FindAllStringSubmatch(d, -1) {
		if !windows[m[1]] {
			t.Errorf("the description names window %q, which KIFF's grammar doesn't have", m[1])
		}
	}
	for _, o := range g.OnExceed {
		if !strings.Contains(d, `on_exceed "`+o.ID+`"`) && !strings.Contains(d, `or "`+o.ID+`"`) && !strings.Contains(d, `on_exceed?: "`+o.ID+`"`) {
			t.Errorf("KIFF's on_exceed %q isn't named in the description", o.ID)
		}
	}
}

// Regression rows (E2, runs 1–21, the drafts and show tools' own):
//   - run 21, on_exceed put in a limit: TestOnExceedGoesOnTheCardNeverInALimit (A4);
//   - run 11, show refused a currency off its rule: tool/show TestACurrencyAnywhereButItsRuleIsSentToItsRule;
//   - a money opening's within refused as unknown (Setup Eval 50192221996): TestAMoneyOpeningsWithinIsACardField.
