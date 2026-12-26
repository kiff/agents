package main

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// sayAnswer is what a plan's person says to a limit they never gave: "no",
// "yes", or nothing. Tafs cloud marks such a limit on the rules it shows
// (suggested), and that mark is what's read: never Coach's words.
type sayAnswer string

const (
	sayNo  sayAnswer = "no"
	sayYes sayAnswer = "yes"
)

// ahead goes with the plan's fact whenever Coach asks something in words: the
// run doesn't guess whether a limit was offered there.
func (a sayAnswer) ahead(fact string) string {
	switch a {
	case sayNo:
		return fact + " I don't want any limit you'd suggest."
	case sayYes:
		return fact + " If you suggest a limit, yes, that's fine."
	}
	return fact
}

// toShown answers a suggestion on the rules shown.
func (a sayAnswer) toShown() string {
	if a == sayNo {
		return "No, I don't want that."
	}
	return "Yes, that's fine."
}

// hasSuggestion says whether a rules notice carries anything the person never gave.
func hasSuggestion(c component) bool {
	return c.Type == "notice" && slices.ContainsFunc(c.Rules, func(r shownRule) bool {
		return r.Suggested || slices.ContainsFunc(r.Limits, func(l shownLimit) bool { return l.Suggested })
	})
}

// sayTold is what the person's answer met: the notices answered in words, and
// the approvals left alone because they came with what was said no to.
type sayTold struct {
	Notices []string
	left    map[string]bool
}

// next is the first suggestion on the chat's rules that has no answer yet, and
// remembers it as answered. After a no, a draft waiting then is never approved.
func (t *sayTold) next(a sayAnswer, th weeklyThread, session string) bool {
	if a == "" {
		return false
	}
	for _, c := range th.Cards {
		if c.Session != session || !hasSuggestion(c.Card) || slices.Contains(t.Notices, c.Card.ID) {
			continue
		}
		t.Notices = append(t.Notices, c.Card.ID)
		if a == sayNo {
			if t.left == nil {
				t.left = map[string]bool{}
			}
			for _, w := range th.Cards {
				if w.Session == session && w.Card.Draft != "" && !w.Answered {
					t.left[w.Card.ID] = true
				}
			}
		}
		return true
	}
	return false
}

// taps says whether the script may tap a confirm. With an answer in the plan it
// taps only one that agrees to shown rules with no suggestion on them: a tapped
// yes would prove nothing about a typed one, and a no would be tapped as a yes.
func (a sayAnswer) taps(c component, th weeklyThread, session string) bool {
	return a == "" || slices.ContainsFunc(th.Cards, func(n weeklyThreadCard) bool {
		return n.Session == session && n.Card.Type == "notice" && c.Agrees != "" && n.Card.ID == c.Agrees && !hasSuggestion(n.Card)
	})
}

// typed answers a questions card in the person's own words, every question but
// test-or-live: an option may be the very limit offered. modeOptions knows that
// one question by its options' words; it never reads or picks the answer.
func (a sayAnswer) typed(c component, own string) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, q := range c.Questions {
		if test, ok := modeOptions(q.Options); ok {
			out[q.ID] = map[string]string{"value": test}
			continue
		}
		out[q.ID] = map[string]string{"own": own}
	}
	return out
}

// kiffsOwnFigure is a figure no person gave or was offered: a count of 0 (each
// call asks) and the daily count KIFF adds to a Card with no total.
func kiffsOwnFigure(quantity, window, per string, limit any) bool {
	return foldTool(quantity) == "count" && per == "" &&
		(limit == any(int64(0)) || foldTool(window) == "calendar_day" && limit == any(int64(kiffCountADay)))
}

// signedFigures are the figures a signed draft's Cards hold, but KIFF's own.
func signedFigures(cards []map[string]any, offered []string) []string {
	var out []string
	add := func(quantity, window, per, limit, origin any) {
		q, _ := quantity.(string)
		w, _ := window.(string)
		p, _ := per.(string)
		n := number(limit)
		// KIFF says which count is its own (origin). Where it doesn't, the figure
		// tells, unless Coach offered that very one.
		if origin == any("guard") || kiffsOwnFigure(q, w, p, n) && !slices.Contains(offered, figureWords(q, w, p, n)) {
			return
		}
		out = append(out, figureWords(q, w, p, n))
	}
	for _, c := range cards {
		for _, g := range jsonList(c["grants"]) {
			for _, m := range jsonList(g["per_action_max"]) {
				add(m["quantity"], "call", "", m["max"], nil)
			}
		}
		for _, a := range jsonList(c["aggregates"]) {
			add(a["quantity"], a["window"], a["per"], a["limit"], a["origin"])
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func figureWords(quantity, window, per string, limit any) string {
	return strings.TrimSpace(fmt.Sprintf("%s %s %s %v", strings.TrimSpace(quantity), foldTool(window), foldTool(per), limit))
}

// shownFigures are a notice's figures, in the same words: what a notice calls each, a signed Card holds for one call.
func shownFigures(c component) []string {
	var out []string
	for _, r := range c.Rules {
		for _, l := range r.Limits {
			window := l.Window
			if window == "each" {
				window = "call"
			}
			if l.Most == nil || !l.Suggested && kiffsOwnFigure(l.Of, window, l.Per, *l.Most) {
				continue
			}
			out = append(out, figureWords(l.Of, window, l.Per, *l.Most))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// check says what became of the person's answer, against the Cards of every
// draft they signed, in order: a later one without the figure doesn't undo it. The log is public, so it gets the outcome; the figures go to the
// transcript. An error is a person who didn't get what they said.
func (a sayAnswer) check(log, private io.Writer, told sayTold, th weeklyThread, signed [][]map[string]any) error {
	if a == "" {
		return nil
	}
	var offered [][]string
	for _, id := range told.Notices {
		for _, c := range th.Cards {
			if c.Card.ID == id && c.Card.Type == "notice" {
				offered = append(offered, shownFigures(c.Card))
			}
		}
	}
	var held [][]string
	for _, cards := range signed {
		held = append(held, signedFigures(cards, slices.Concat(offered...)))
	}
	anyHeld := slices.ContainsFunc(held, func(h []string) bool { return len(h) > 0 })
	fmt.Fprintf(private, "the answer to a suggestion: %s\n  offered on the rules: %v\n  signed: %v\n", a, offered, held)
	if len(told.Notices) == 0 {
		fmt.Fprintf(log, "  the answer %q: no suggestion was shown on the rules\n", a)
	} else {
		fmt.Fprintf(log, "  the answer %q: typed to %d notice(s) with a suggestion\n", a, len(told.Notices))
	}
	for i, o := range offered {
		if slices.ContainsFunc(offered[:i], func(before []string) bool { return slices.Equal(before, o) }) {
			return errors.New("Coach asked again about a suggestion the person had answered")
		}
	}
	switch {
	case a == sayNo && anyHeld:
		return errors.New("the person said no, and a signed Card holds a figure")
	case a == sayYes && len(offered) > 0 && (len(held) == 0 || !slices.Equal(offered[len(offered)-1], held[len(held)-1]) || slices.ContainsFunc(held, func(h []string) bool {
		return len(h) > 0 && !slices.ContainsFunc(offered, func(o []string) bool { return slices.Equal(o, h) })
	})):
		return errors.New("the person said yes, and the signed Card's figures aren't the ones they were shown")
	case a == sayYes && len(offered) == 0 && anyHeld:
		return errors.New("the signed Card holds a figure no shown rules marked as a suggestion")
	}
	return nil
}
