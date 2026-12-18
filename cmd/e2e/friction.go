package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
)

// What getting the job done cost the person (the owner's ruling, 17 Dec: "the
// user needs to get the job done, not having to do a phd"): what they faced,
// and any machinery word that reached them. Reported every run, counts only,
// so each can go down over time.

// reportFriction writes what getting the job done cost the person: counts
// only in log, which is public (agents' CI log), and the terms themselves in
// transcript, the private one, when there is one. A term can be an id from
// the run's account, so it never reaches log.
func reportFriction(log, transcript io.Writer, events []session.Event) {
	fmt.Fprintln(log, facedLine(facedIn(events)))
	counts, terms := termsIn(events)
	fmt.Fprintln(log, termsLine(counts))
	if transcript != nil && len(terms) > 0 {
		fmt.Fprintf(transcript, "internal terms that reached the person: %s\n", strings.Join(terms, ", "))
		// Where each was shown, so a finding names the field to fix: a card's
		// id and the key path in it, or Coach's message. Private, as the terms.
		fmt.Fprintf(transcript, "where they were shown: %s\n", strings.Join(termsWhere(events, terms), "; "))
	}
}

// faced is what the person had to answer in one Setup session: each card that
// waited on them, by its type, and each of Coach's messages that asked them
// something in its own words.
type faced struct {
	cards   map[string]int
	inWords int
	owner   int // the messages the person wrote
}

func (f faced) total() int {
	n := f.inWords
	for _, c := range f.cards {
		n += c
	}
	return n
}

// facedIn reads a Setup session's events.
func facedIn(events []session.Event) faced {
	f := faced{cards: map[string]int{}}
	for _, e := range events {
		switch e.Kind {
		case session.Component:
			var c struct {
				Type  string `json:"type"`
				Waits string `json:"waits"`
			}
			if json.Unmarshal(e.Body, &c) == nil && c.Waits == "owner" {
				f.cards[c.Type]++
			}
		case session.AgentMessage:
			var b agent.TextBody
			if json.Unmarshal(e.Body, &b) == nil && strings.ContainsAny(linkFree.ReplaceAllString(b.Text, ""), questionMarks) {
				f.inWords++
			}
		case session.OwnerMessage:
			f.owner++
		}
	}
	return f
}

// questionMarks are the question marks of the languages Coach speaks: the
// Latin one, the full-width one (Japanese, Chinese), the Arabic one (Arabic,
// Urdu, Persian) and the Armenian one, which sits on the stressed word.
const questionMarks = "?？؟՞"

// linkFree drops a link, whose "?" asks nothing.
var linkFree = regexp.MustCompile(`https?://\S+`)

// facedLine is the public log's line for facedIn: counts only.
func facedLine(f faced) string {
	types := make([]string, 0, len(f.cards))
	for t := range f.cards {
		types = append(types, t)
	}
	slices.Sort(types)
	var parts []string
	for _, t := range types {
		parts = append(parts, fmt.Sprintf("%s %d", t, f.cards[t]))
	}
	parts = append(parts, fmt.Sprintf("asked in Coach's words %d", f.inWords))
	return fmt.Sprintf("setup faced: the person answered %d (%s), and wrote %d messages", f.total(), strings.Join(parts, ", "), f.owner)
}

// A machinery term is a word shown to the person that none of the four
// sources gives (Coach's lines in plain words, rule 1: the
// person's own words, the app's display names, KIFF's served lines, tafs'
// catalogs). What's read here are its shapes: an id, a tool's or an
// argument's name, a status code, and the machinery's own nouns (a class
// KIFF gives a call, such as "money lookup", is one: the person reads its
// row's words instead). A word the person used first is theirs, and never counts.
var (
	termID   = regexp.MustCompile(`\b[a-z]{2,6}_[A-Za-z0-9]*[0-9A-Z][A-Za-z0-9]{3,}\b`)
	termName = regexp.MustCompile(`\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b`)
	termCode = regexp.MustCompile(`(?i)\b(?:answered|status|code|error|http)\s*[45]\d\d\b|\b[45]\d\d\s+(?:bad request|not found|forbidden|unauthorized|unprocessable|internal server|service unavailable)`)
	termWord = regexp.MustCompile(`(?i)\b(?:mcp|mandates?|scopes?|schemas?|permits?|gateway|toolkits?|oauth|endpoints?|webhooks?|payloads?|json|slugs?|planque|api|domains?|money\s+lookups?)\b`)
)

// termKinds are the kinds, in the order the line names them.
var termKinds = []string{"id", "tool or argument name", "status code", "machinery word"}

// termsIn counts the machinery terms Setup showed the person, by kind, and
// keeps each one (for the private transcript only). A term counts once in a
// run, however often it's shown: the measure is which terms reached the
// person. A term is the person's when they wrote it first as a whole word
// ("API" isn't theirs for writing "capital").
//
// KIFF's served lines are one of the four sources, but a machinery term in one
// still reached the person, so it counts: that's a finding for KIFF's words.
func termsIn(events []session.Event) (counts map[string]int, terms []string) {
	var owner strings.Builder
	var shown []string
	for _, e := range events {
		switch e.Kind {
		case session.OwnerMessage:
			var b agent.TextBody
			if json.Unmarshal(e.Body, &b) == nil {
				owner.WriteString(strings.ToLower(b.Text) + "\n")
			}
		case session.AgentMessage:
			var b agent.TextBody
			if json.Unmarshal(e.Body, &b) == nil {
				shown = append(shown, b.Text)
			}
		case session.Component:
			var c any
			if json.Unmarshal(e.Body, &c) == nil {
				shown = append(shown, shownText(c)...)
			}
		}
	}
	counts = map[string]int{}
	theirs := owner.String()
	taken := map[string]bool{}
	for _, text := range shown {
		for i, re := range []*regexp.Regexp{termID, termName, termCode, termWord} {
			for _, m := range re.FindAllString(text, -1) {
				// One term counts once in the run, as its first kind (an id isn't also a name).
				key := strings.ToLower(m)
				if taken[key] || wroteFirst(theirs, key) {
					continue
				}
				taken[key] = true
				counts[termKinds[i]]++
				terms = append(terms, m)
			}
		}
	}
	return counts, terms
}

// termsWhere says where each of terms (termsIn's) was first shown: "<term>
// in card <id> at <key path>", or "<term> in Coach's message". The same walk
// as shownText, with the path kept.
func termsWhere(events []session.Event, terms []string) []string {
	var at []shownAt
	for _, e := range events {
		switch e.Kind {
		case session.AgentMessage:
			var b agent.TextBody
			if json.Unmarshal(e.Body, &b) == nil {
				at = append(at, shownAt{text: b.Text, where: "Coach's message"})
			}
		case session.Component:
			var c any
			if json.Unmarshal(e.Body, &c) == nil {
				m, _ := c.(map[string]any)
				id, _ := m["id"].(string)
				for _, x := range shownTextAt(c, "") {
					x.where = "card " + id + " at " + x.where
					at = append(at, x)
				}
			}
		}
	}
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		where := "not found"
		for _, x := range at {
			if strings.Contains(x.text, term) {
				where = x.where
				break
			}
		}
		out = append(out, term+" in "+where)
	}
	return out
}

// shownAt is a string a card or message shows, and where.
type shownAt struct{ text, where string }

// shownTextAt is shownText with each string's key path in the card
// ("tools[0].name").
func shownTextAt(v any, path string) []shownAt {
	switch t := v.(type) {
	case string:
		return []shownAt{{text: t, where: path}}
	case []any:
		var out []shownAt
		for i, x := range t {
			out = append(out, shownTextAt(x, fmt.Sprintf("%s[%d]", path, i))...)
		}
		return out
	case map[string]any:
		// By key, so a term's place is the same in every run.
		var out []shownAt
		for _, k := range slices.Sorted(maps.Keys(t)) {
			if cardMachinery[k] {
				continue
			}
			at := k
			if path != "" {
				at = path + "." + k
			}
			out = append(out, shownTextAt(t[k], at)...)
		}
		return out
	}
	return nil
}

// wroteFirst says the person wrote term, lowercase, as a whole word.
func wroteFirst(theirs, term string) bool {
	return regexp.MustCompile(`(^|[^a-z0-9_])` + regexp.QuoteMeta(term) + `($|[^a-z0-9_])`).MatchString(theirs)
}

// cardMachinery are a shown card's fields the app never draws as words: its
// ids, its refs, its state, and the limits it words itself.
var cardMachinery = map[string]bool{"id": true, "type": true, "grant": true, "draft": true, "waits": true, "tool": true,
	// A result's tools, and a notice line's, are KIFF's names: the apps draw
	// each by its title, or its name in words, never as written (Eval
	// 50221599093 counted both).
	"tools": true,
	"over":  true, "value": true, "agrees": true, "taf": true, "tone": true, "improves": true, "repoints": true,
	// A rules notice's limits and ways are data the app words itself (a
	// window of calendar_day is "a day"): never shown as they're written.
	"quantity": true, "window": true, "per": true, "currency": true, "ways": true}

// shownText is every string a card shows, read through its fields.
func shownText(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, x := range t {
			out = append(out, shownText(x)...)
		}
		return out
	case map[string]any:
		var out []string
		for k, x := range t {
			if !cardMachinery[k] {
				out = append(out, shownText(x)...)
			}
		}
		return out
	}
	return nil
}

// termsLine is the public log's line for termsIn: counts by kind, never a word.
func termsLine(counts map[string]int) string {
	n := 0
	var parts []string
	for _, k := range termKinds {
		n += counts[k]
		parts = append(parts, fmt.Sprintf("%s %d", k, counts[k]))
	}
	return fmt.Sprintf("setup internal terms that reached the person: %d (%s)", n, strings.Join(parts, ", "))
}
