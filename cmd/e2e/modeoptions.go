package main

import "strings"

// What tells a test-or-live choice's options apart, in the owners'
// languages. Test is read first: "Test mode (no real money)" is test.
var (
	testWords = []string{"test", "prueba", "टेस्ट", "ٹیسٹ", "synag"}
	liveWords = []string{"live", "real", "producción", "en vivo", "लाइव", "असली", "لائیو", "حقیقی", "hakyky", "janly"}
)

// modeOptions returns the test option, when the options offer test and live.
func modeOptions(options []option) (test string, ok bool) {
	live := false
	for _, o := range options {
		l := strings.ToLower(o.Label + " " + o.Value)
		switch {
		case containsAny(l, testWords):
			if test == "" {
				test = o.Value
			}
		case containsAny(l, liveWords):
			live = true
		}
	}
	return test, test != "" && live
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}
