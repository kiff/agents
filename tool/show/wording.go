package show

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Wording is a claim an agent may make only once the run did it, as a definition gives it: a message whose words match one
// of Patterns is held unless the same run made one of the calls UnlessDone names, a tool ("memory") or a tool and the action
// its input names ("memory:write"), and it went through. Fix is what the agent is told. Each pattern is RE2, matched without
// case on whole words (an edge is anything but a letter or a digit, in any script).
//
// Instead is what a message says in place of each sentence that makes the claim unbacked once the agent can't be asked to
// word it again (Unbacked): the claim is never said as written ("I didn't save that.").
//
// A rule with no UnlessDone is a list of phrases and nothing else. No such list decides what is shown or said: definitions
// that still send one are read, and it's left aside (Claims).
type Wording struct {
	Patterns   []string `json:"patterns"`
	UnlessNext []string `json:"unless_next,omitempty"` // read with the lists, and left aside with them
	UnlessDone []string `json:"unless_done,omitempty"`
	Instead    string   `json:"instead,omitempty"`
	Fix        string   `json:"fix"`
}

// Claims are the rules a run's own record can answer.
func Claims(rules []Wording) []Wording {
	return slices.DeleteFunc(slices.Clone(rules), func(w Wording) bool { return len(w.UnlessDone) == 0 })
}

// Limits on a definition's wording rules.
const (
	MaxWordingRules    = 32
	MaxWordingPatterns = 32
	MaxWordingPattern  = 500
	MaxWordingFix      = 500
	MaxWordingDone     = 16
)

// CheckWording says what's wrong with a definition's wording rules, or nil.
func CheckWording(rules []Wording) error {
	if len(rules) > MaxWordingRules {
		return fmt.Errorf("wording: at most %d rules", MaxWordingRules)
	}
	for i, w := range rules {
		if len(w.UnlessDone) == 0 && w.Instead == "" {
			continue // left aside (Claims)
		}
		if len(w.Patterns) == 0 || len(w.Patterns) > MaxWordingPatterns {
			return fmt.Errorf("wording %d: 1 to %d patterns", i, MaxWordingPatterns)
		}
		for _, p := range w.Patterns {
			if strings.TrimSpace(p) == "" || len(p) > MaxWordingPattern {
				return fmt.Errorf("wording %d: a pattern is empty or longer than %d bytes", i, MaxWordingPattern)
			}
			if _, err := compiled(p); err != nil {
				return fmt.Errorf("wording %d: %v", i, err)
			}
		}
		if len(w.UnlessDone) > MaxWordingDone {
			return fmt.Errorf("wording %d: at most %d calls in unless_done", i, MaxWordingDone)
		}
		for _, d := range w.UnlessDone {
			if tool, action, _ := strings.Cut(d, ":"); strings.TrimSpace(tool) == "" || tool != strings.TrimSpace(tool) || strings.Contains(action, ":") || action != strings.TrimSpace(action) {
				return fmt.Errorf("wording %d: unless_done names a tool or tool:action, not %q", i, d)
			}
		}
		if w.Instead != "" && (len(w.UnlessDone) == 0 || strings.TrimSpace(w.Instead) == "" || utf8.RuneCountInString(w.Instead) > MaxWordingFix) {
			return fmt.Errorf("wording %d: instead goes with unless_done, 1 to %d characters", i, MaxWordingFix)
		}
		if strings.TrimSpace(w.Fix) == "" || utf8.RuneCountInString(w.Fix) > MaxWordingFix {
			return fmt.Errorf("wording %d: fix is 1 to %d characters", i, MaxWordingFix)
		}
	}
	return nil
}

var patterns sync.Map // pattern → *regexp.Regexp

// compiled is p on whole words, without case, compiled once.
func compiled(p string) (*regexp.Regexp, error) {
	if re, ok := patterns.Load(p); ok {
		return re.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(`(?i)(?:^|[^\pL\pN])(?:` + p + `)(?:$|[^\pL\pN])`)
	if err != nil {
		return nil, err
	}
	patterns.Store(p, re)
	return re, nil
}

// Claim is the first match in text of one of w's patterns, lower-cased and trimmed to the phrase itself (never the words
// around it, so it's safe in a public log); "" when there's none.
func Claim(text string, w Wording) string {
	for _, p := range w.Patterns {
		if re, err := compiled(p); err == nil {
			if phrase := strings.TrimFunc(re.FindString(text), edge); phrase != "" {
				return strings.ToLower(phrase)
			}
		}
	}
	return ""
}

// edge is a character that isn't part of a word: what bounds a match.
func edge(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }

// SaidAfter is why text, a message the agent is about to say, breaks one of
// rules: the phrase and the rule's fix.
// "" when it breaks none. done names the calls the message's run made ("tool"
// and "tool:action", for each that went through): a rule one of whose
// UnlessDone is among them doesn't hold it.
func SaidAfter(text string, rules []Wording, done map[string]bool) string {
	for _, w := range rules {
		if backed(w, done) {
			continue
		}
		if p := Claim(text, w); p != "" {
			return fmt.Sprintf("your message says %q: %s", p, w.Fix)
		}
	}
	return ""
}

// sentences are text cut after each sentence's end (., !, ?, their full-width
// forms, a line break), each keeping its end and the spaces after it.
var sentences = regexp.MustCompile(`[^.!?。！？\n]*(?:[.!?。！？\n]+\s*|$)`)

// Unbacked is text with every sentence that makes a claim of a rule with
// UnlessDone and Instead, none of whose calls is in done, replaced by the
// rule's Instead: once where such sentences follow each other, the rest of the
// message as written. why is the first such claim, as SaidAfter says it; "" and
// text itself when there's none.
func Unbacked(text string, rules []Wording, done map[string]bool) (out, why string) {
	var b strings.Builder
	replaced := false // the sentence before was replaced
	space := ""       // the spaces after the replaced sentences, written before what follows
	for _, sen := range sentences.FindAllString(text, -1) {
		if sen == "" {
			continue
		}
		instead := ""
		for _, w := range rules {
			if w.Instead == "" || backed(w, done) {
				continue
			}
			if p := Claim(sen, w); p != "" {
				if why == "" {
					why = fmt.Sprintf("your message says %q: %s", p, w.Fix)
				}
				instead = strings.TrimSpace(w.Instead)
				break
			}
		}
		if instead == "" {
			b.WriteString(space)
			b.WriteString(sen)
			space, replaced = "", false
			continue
		}
		if !replaced {
			b.WriteString(space)
			b.WriteString(instead)
		}
		// What follows the last of the replaced sentences: a line break stays one.
		space, replaced = sen[len(strings.TrimRightFunc(sen, unicode.IsSpace)):], true
	}
	if why == "" {
		return text, ""
	}
	return b.String(), why
}

// backed reports whether one of the calls w's claims need is in done.
func backed(w Wording, done map[string]bool) bool {
	for _, d := range w.UnlessDone {
		if done[d] {
			return true
		}
	}
	return false
}
