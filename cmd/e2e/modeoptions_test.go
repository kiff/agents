package main

import "testing"

// A test-or-live choice is told in these languages too: the option that says test, whatever its value.
func TestATestOrLiveChoiceIsToldInTheNewerLanguages(t *testing.T) {
	for lang, options := range map[string][2]string{
		"hi": {"टेस्ट मोड (असली पैसा नहीं)", "लाइव मोड"},
		"ur": {"ٹیسٹ موڈ (حقیقی پیسہ نہیں)", "لائیو موڈ"},
		"tk": {"Synag režimi (hakyky pul däl)", "Janly režim"},
	} {
		test, ok := modeOptions([]option{{Value: "a", Label: options[0]}, {Value: "b", Label: options[1]}})
		if !ok || test != "a" {
			t.Errorf("%s: test option %q, offers both %v", lang, test, ok)
		}
		// Only one of the two: no choice between them.
		if _, ok := modeOptions([]option{{Value: "a", Label: options[0]}}); ok {
			t.Errorf("%s: one option is no choice", lang)
		}
	}
}
