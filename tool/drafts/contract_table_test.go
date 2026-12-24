package drafts

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kiff/cloud/contract"
)

// Table A: Cards that a conversation from before the notice still sends are taken only with what KIFF's Card has. It reads
// KIFF's own types (contract.Card, by reflection), never a list copied here. A4 (on_exceed's place)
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

// Regression rows (E2, runs 1–21, the drafts and show tools' own):
//   - run 21, on_exceed put in a limit: TestOnExceedGoesOnTheCardNeverInALimit (A4);
//   - run 11, show refused a currency off its rule: tool/show TestACurrencyAnywhereButItsRuleIsSentToItsRule;
//   - a money opening's within refused as unknown (Setup Eval 50192221996): TestAMoneyOpeningsWithinIsACardField.
