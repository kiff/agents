package show

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A rules notice says, line by line, where each rule is kept: on the Card
// (KeptCard), by the connection (KeptConnection), by KIFF (KeptKIFF), or only
// in the taf's instructions (KeptInstructions). The agent sends the lines with
// their Kept, never the ending: show writes the notice's text from them, each
// line's words then the definition's ending for its Kept in the notice's
// language (KeptWords), so an ending can't be dropped or reworded, and what
// each line claims is data the checks after it read. A Card's line has no
// ending.
const (
	KeptCard         = "card"
	KeptConnection   = "connection"
	KeptKIFF         = "kiff"
	KeptInstructions = "instructions"
)

// Kepts are the places a line may say it's kept, KeptCard first.
var Kepts = []string{KeptCard, KeptConnection, KeptKIFF, KeptInstructions}

// KIFFHolds are the only things a KeptKIFF line may say KIFF does, by its
// What: KIFF writes a taf's AI disclosure into what it sends outside
// (disclosure), counts the reads every Card carries (reads_total), and holds a
// call past its limit for the owner (held_approval). "KIFF adds it" is the
// strongest of the four claims, so it is only ever one of these.
var KIFFHolds = []string{"disclosure", "reads_total", "held_approval"}

// Line is one line of a rules notice: its words, where it's kept, the tools
// it's about (a Card's or a connection's line: tools the notice's rules name),
// and, for KIFF's, which of KIFFHolds it is.
type Line struct {
	Text  string   `json:"text"`
	Kept  string   `json:"kept"`
	Tools []string `json:"tools,omitempty"`
	What  string   `json:"what,omitempty"`
}

// KeptWords are a definition's endings for a rules notice's lines: by
// language (ISO 639-1), the words for each Kept but KeptCard, such as
// {"en": {"connection": "(the connection keeps it)", "kiff": "(KIFF adds it)",
// "instructions": "(in its instructions)"}}.
type KeptWords map[string]map[string]string

// Limits on a notice's lines and a definition's endings.
const (
	MaxLines     = 32
	MaxLine      = 300
	MaxKeptWords = 80
)

// TextOnlyUntil ends the rollover: until then a rules notice may still carry
// its own text and no lines, as before lines, and is graded as it was. From
// then, show refuses it. A test fails once it has passed, so it can't stay.
var TextOnlyUntil = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

// now is show's clock, for the rollover.
var now = time.Now

var langCode = regexp.MustCompile(`^[a-z]{2}$`)

// CheckKeptWords says what's wrong with a definition's endings, or nil: each
// language has a two-letter code and all three endings, each 1 to
// MaxKeptWords characters, on one line.
func CheckKeptWords(kw KeptWords) error {
	for lang, words := range kw {
		if !langCode.MatchString(lang) {
			return fmt.Errorf("kept_words: %q isn't a two-letter language code", lang)
		}
		for _, k := range Kepts[1:] {
			w := strings.TrimSpace(words[k])
			if w == "" || utf8.RuneCountInString(w) > MaxKeptWords || strings.ContainsAny(w, "\n\r") {
				return fmt.Errorf("kept_words %s: %q is 1 to %d characters on one line", lang, k, MaxKeptWords)
			}
		}
		for k := range words {
			if !slices.Contains(Kepts[1:], k) {
				return fmt.Errorf("kept_words %s: %q isn't connection, kiff or instructions", lang, k)
			}
		}
	}
	return nil
}

// WithKeptWords returns t writing a rules notice's lines with kw's endings.
func (t Tool) WithKeptWords(kw KeptWords) Tool {
	t.keptWords = kw
	return t
}

// markupLike is a line that carries markup or a line break: a line is drawn as
// plain text, one line, and never read as anything else.
var markupLike = regexp.MustCompile(`[<>\x60\n\r]|\]\(|\*\*`)

// drawLines checks a rules notice's lines and writes its text from them, or
// says what to fix. A notice with no lines is as before until TextOnlyUntil.
func (t Tool) drawLines(c *Component, ownText bool) error {
	if c.Type != "notice" {
		return nil
	}
	if len(c.Lines) == 0 {
		if len(c.Rules) > 0 && !now().Before(TextOnlyUntil) {
			return fmt.Errorf("a rules notice sends lines: [{text, kept: card|connection|kiff|instructions, tools?, what?}] and lang, and no text: show writes the text")
		}
		if c.Lang != "" {
			return fmt.Errorf("lang goes with lines")
		}
		return payFiguresHeld(c.Rules, c.Text, nil)
	}
	// A definition with no endings (written before them, until its next
	// Upgrade) is never offered lines, and a notice sent with them anyway is
	// shown, not refused: refused, it left the owner a "your OK" with no card,
	// and the confirm agreeing to it unmade (Eval 44452262404). Its own text
	// when it has one, else its lines' words, one a line, with no endings.
	if len(t.keptWords) == 0 {
		if err := textOnly(c); err != nil {
			return err
		}
		return payFiguresHeld(c.Rules, c.Text, nil)
	}
	if ownText {
		return fmt.Errorf("a notice with lines has no text of its own: show writes it from the lines, with each line's ending")
	}
	if len(c.Rules) == 0 {
		return fmt.Errorf("lines go on a rules notice, with its rules")
	}
	if len(c.Lines) > MaxLines {
		return fmt.Errorf("lines: at most %d", MaxLines)
	}
	words, ok := t.keptWords[c.Lang]
	if !ok {
		return fmt.Errorf("lang is the owner's language, one of %s", strings.Join(t.langs(), ", "))
	}
	ruled := make([]string, 0, len(c.Rules))
	for _, r := range c.Rules {
		ruled = append(ruled, r.Tool)
	}
	text := make([]string, 0, len(c.Lines))
	for i, l := range c.Lines {
		n := utf8.RuneCountInString(strings.TrimSpace(l.Text))
		if n == 0 || n > MaxLine {
			return fmt.Errorf("line %d: text is 1 to %d characters", i+1, MaxLine)
		}
		if markupLike.MatchString(l.Text) {
			return fmt.Errorf("line %d: plain words on one line, no markup", i+1)
		}
		if e := t.typedEnding(l.Text); e != "" {
			return fmt.Errorf("line %d: leave out %q: show adds each line's ending from its kept", i+1, e)
		}
		switch l.Kept {
		case KeptCard, KeptConnection:
			if len(l.Tools) == 0 {
				return fmt.Errorf("line %d: a %s line names its tools", i+1, l.Kept)
			}
			for _, tl := range l.Tools {
				if !slices.Contains(ruled, tl) {
					return fmt.Errorf("line %d: %q isn't a tool of this notice's rules", i+1, tl)
				}
			}
		case KeptKIFF:
			if !slices.Contains(KIFFHolds, l.What) {
				return fmt.Errorf("line %d: KIFF keeps only %s (what); anything else is the Card's, the connection's or in its instructions", i+1, strings.Join(KIFFHolds, ", "))
			}
		case KeptInstructions:
		default:
			return fmt.Errorf("line %d: kept is one of %s", i+1, strings.Join(Kepts, ", "))
		}
		if l.Kept != KeptKIFF && l.What != "" {
			return fmt.Errorf("line %d: what is for a kiff line", i+1)
		}
		if pay := payLimitElsewhere(ruled, l); pay != "" {
			return fmt.Errorf("line %d: %s pays a checkout, so its limits are its Card's purchase rule, which KIFF holds and counts: never in the taf's instructions or by the connection. "+
				"Put the figure in %s's rules as a limit (a day's purchases: count, calendar_day; an hour's: count, rolling_1h; each over refuse) and keep the line on the Card", i+1, pay, pay)
		}
		line := strings.TrimSpace(l.Text)
		if l.Kept != KeptCard {
			line += " " + words[l.Kept]
		}
		text = append(text, line)
	}
	c.Text = strings.Join(text, "\n")
	if utf8.RuneCountInString(c.Text) > MaxText {
		return fmt.Errorf("the lines come to more than %d characters: fewer or shorter lines", MaxText)
	}
	return payFiguresHeld(c.Rules, c.Text, c.Lines)
}

// textOnly shows a notice sent with lines to a definition with no endings in
// the form that definition takes: its own text, or, with none, the lines'
// words as its text, each checked as a line is. Lines and lang go.
func textOnly(c *Component) error {
	if c.Text == "" {
		text := make([]string, 0, len(c.Lines))
		for i, l := range c.Lines {
			line := strings.TrimSpace(l.Text)
			if n := utf8.RuneCountInString(line); n == 0 || n > MaxLine {
				return fmt.Errorf("line %d: text is 1 to %d characters", i+1, MaxLine)
			}
			if markupLike.MatchString(l.Text) {
				return fmt.Errorf("line %d: plain words on one line, no markup", i+1)
			}
			text = append(text, line)
		}
		c.Text = strings.Join(text, "\n")
		if utf8.RuneCountInString(c.Text) > MaxText {
			return fmt.Errorf("the lines come to more than %d characters: fewer or shorter lines", MaxText)
		}
	}
	c.Lines, c.Lang = nil, ""
	return nil
}

// typedEnding is an ending of any language that text already carries, or "".
func (t Tool) typedEnding(text string) string {
	lower := strings.ToLower(text)
	for _, lang := range t.langs() {
		for _, k := range Kepts[1:] {
			if e := t.keptWords[lang][k]; e != "" && strings.Contains(lower, strings.ToLower(e)) {
				return e
			}
		}
	}
	return ""
}

// langs are the languages t has endings for, sorted.
func (t Tool) langs() []string {
	langs := make([]string, 0, len(t.keptWords))
	for l := range t.keptWords {
		langs = append(langs, l)
	}
	slices.Sort(langs)
	return langs
}

// checkoutPay matches a browser's pay as planque names its tool: browse_pay, or browse_pay_ and its suffix.
var checkoutPay = regexp.MustCompile(`^browse_pay(_[a-z0-9]+)?$`)

// aFigure is a number written in digits, the way a limit is said on a line.
var aFigure = regexp.MustCompile(`\d`)

// payLimitElsewhere names the checkout pay a line keeps a limit of anywhere but its Card, or "": in a notice whose
// rules have a pay, a line kept in the instructions or by the connection that names the pay, or names no tool and
// writes a figure. A pay's limits are its grant's purchase rule, drafted from the rules, so a figure kept elsewhere is
// held by nothing (30 Nov, a test purchase: "At most 3 purchases a day (in its instructions)" over rules with no count).
func payLimitElsewhere(ruled []string, l Line) string {
	if l.Kept != KeptInstructions && l.Kept != KeptConnection {
		return ""
	}
	pay := ""
	for _, r := range ruled {
		if checkoutPay.MatchString(strings.ToLower(strings.TrimSpace(r))) {
			pay = r
			break
		}
	}
	if pay == "" {
		return ""
	}
	for _, tl := range l.Tools {
		if checkoutPay.MatchString(strings.ToLower(strings.TrimSpace(tl))) {
			return tl
		}
	}
	if len(l.Tools) == 0 && aFigure.MatchString(l.Text) {
		return pay
	}
	return ""
}

// kiffsCount is KIFF's own count of a tool's calls a day, which a notice may say beside the owner's figures.
const kiffsCount = 10000

// writtenNumber is a number as a notice writes it, separators and all ("5", "15,00", "10,000", "1 000").
var writtenNumber = regexp.MustCompile(`\d(?:[\d\s.,\x{00a0}\x{202f}']*\d)?`)

// payFiguresHeld refuses a notice whose rules have a checkout pay when its words say a figure no rule carries: a pay's
// limits are its purchase rule, drafted from the rules, so a figure only the words give is held by nothing (30 Nov, a
// test purchase: "At most 5 EUR a purchase and 15 EUR a day" over a pay's rules carrying only a count). A figure is
// held when it's a rule's limit, in the Card's units or a hundredth of them (5 for 500 cents), or KIFF's own count.
//
// A pay's delivery address is written as the owner gave it (its first line, postcode and city, and its name, second
// line and region when given), else the notice is refused naming the field; those words then come out of the text
// before any figure is read, so a street's number never stands in for a limit, nor holds a figure no rule carries.
//
// It also refuses a pay's notice that leaves out one of the pay's own limits: the owner agrees to the purchase rule by
// its words, so each figure the Card will hold is written (3 Dec, a Card revision: "The Card's limits don't change",
// with no figure, reached Agree). A limit of 0 is the rule's mode, said in words, and needn't be. Each limit is written
// on a Card line that names the pay (with lines), an amount as money (beside its currency) and a count as a plain
// number, so a count of 5 never writes a limit of 5 euros.
func payFiguresHeld(rules []Rule, text string, lines []Line) error {
	pay := ""
	var payRule Rule
	held := map[float64]bool{kiffsCount: true}
	for _, r := range rules {
		if pay == "" && checkoutPay.MatchString(strings.ToLower(strings.TrimSpace(r.Tool))) {
			pay, payRule = r.Tool, r
		}
		for _, l := range r.Limits {
			if l.Limit != nil {
				held[float64(*l.Limit)] = true
				held[float64(*l.Limit)/100] = true
			}
		}
	}
	if pay == "" {
		return nil
	}
	if err := addressWritten(pay, payRule.DeliverTo, text); err != nil {
		return err
	}
	text = cutAddress(payRule.DeliverTo, text)
	for _, f := range figuresIn(text) {
		if !anyHeld(f.written, held) {
			return fmt.Errorf("the notice says %s, but no rule carries it: %s pays a checkout, and its purchase rule is drafted from the rules, so a figure only the words give is held by nothing. "+
				"Put each of its limits in %s's rules (each purchase: sum(amount), call; a day's amount: sum(amount), calendar_day; a day's purchases: count, calendar_day; an hour's: count, rolling_1h; each over refuse), in the Card's units, and show the notice again", f.written, pay, pay)
		}
	}
	// Where the pay's limits are read: its own Card lines when the notice has lines, else the whole text.
	where, missing := text, "the notice doesn't say"
	if len(lines) > 0 {
		var own []string
		for _, l := range lines {
			if l.Kept == KeptCard && slices.Contains(l.Tools, pay) {
				own = append(own, cutAddress(payRule.DeliverTo, l.Text))
			}
		}
		where, missing = strings.Join(own, "\n"), "no Card line naming "+pay+" says"
	}
	written := figuresIn(where)
	for _, l := range payRule.Limits {
		if l.Limit == nil || *l.Limit == 0 {
			continue
		}
		money := sumPattern.MatchString(l.Quantity)
		own, as := map[float64]bool{float64(*l.Limit): true}, "a plain number"
		if money {
			own, as = map[float64]bool{float64(*l.Limit) / 100: true, float64(*l.Limit): true}, "money, beside its currency (€5)"
		}
		if !slices.ContainsFunc(written, func(f figure) bool { return f.money == money && anyHeld(f.written, own) }) {
			return fmt.Errorf("%s %s's limit %s, %d (%s), written as %s: the owner agrees to a purchase rule by its words, so the notice writes every limit its Card will hold, in digits, "+
				"on a Card line naming %s, a change's notice too, with the ones that don't change. Write each of %s's limits and show the notice again", missing, pay, l.Quantity, *l.Limit, l.Window, as, pay, pay)
		}
	}
	return nil
}

// figure is a number as a notice writes it, and whether it's written as money (beside a currency).
type figure struct {
	written string
	money   bool
}

var (
	currencyBefore = regexp.MustCompile(`(?i)(?:€|\$|£|\b(?:eur|usd|gbp))\s?$`)
	currencyAfter  = regexp.MustCompile(`(?i)^\s?(?:€|\$|£|(?:eur|euros?|usd|gbp|dollars?)\b)`)
)

// figuresIn are text's written numbers, each with whether a currency is beside it.
func figuresIn(text string) []figure {
	var out []figure
	for _, at := range writtenNumber.FindAllStringIndex(text, -1) {
		m := strings.TrimRight(text[at[0]:at[1]], " \u00a0\u202f")
		out = append(out, figure{written: m, money: currencyBefore.MatchString(text[:at[0]]) || currencyAfter.MatchString(text[at[0]+len(m):])})
	}
	return out
}

// addressField is one of a delivery address's fields as the notice writes it, by its name in the rules.
type addressField struct{ name, value string }

func addressFields(a *Address) []addressField {
	if a == nil {
		return nil
	}
	// The longest first, so a postcode inside a line is cut with its line.
	return slices.DeleteFunc([]addressField{{"line1", a.Line1}, {"line2", a.Line2}, {"name", a.Name}, {"region", a.Region}, {"city", a.City}, {"postal_code", a.PostalCode}},
		func(f addressField) bool { return strings.TrimSpace(f.value) == "" })
}

// addressPattern matches a field's words in a notice, whatever its case and however its spaces are written.
func addressPattern(value string) *regexp.Regexp {
	words := strings.Fields(value)
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	return regexp.MustCompile(`(?i)` + strings.Join(words, `[\s\x{00a0}\x{202f}]+`))
}

// addressWritten says which of a pay's delivery address fields the notice doesn't write as the owner gave it, or nil.
func addressWritten(pay string, a *Address, text string) error {
	for _, f := range addressFields(a) {
		if !addressPattern(f.value).MatchString(text) {
			return fmt.Errorf("the notice doesn't write %s's delivery address as the owner gave it: its %s, %q, isn't in the words. "+
				"The owner agrees to where purchases go by the notice, so it writes the address as deliver_to has it (line1, postal_code and city, and name, line2 and region when given), on the Card's line, and show the notice again", pay, f.name, f.value)
		}
	}
	return nil
}

// cutAddress takes a delivery address's fields out of text, so their numbers are never read as figures.
func cutAddress(a *Address, text string) string {
	for _, f := range addressFields(a) {
		text = addressPattern(f.value).ReplaceAllString(text, " ")
	}
	return text
}

// readings are the values a written number may be, as anyHeld reads it.
func readings(written string) []float64 {
	raw := strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", "'", "").Replace(written)
	var out []float64
	if last := strings.LastIndexAny(raw, ".,"); last >= 0 {
		if f, err := strconv.ParseFloat(strings.NewReplacer(".", "", ",", "").Replace(raw[:last])+"."+raw[last+1:], 64); err == nil {
			out = append(out, f)
		}
	}
	if f, err := strconv.ParseFloat(strings.NewReplacer(".", "", ",", "").Replace(raw), 64); err == nil {
		out = append(out, f)
	}
	return out
}

// anyHeld says whether a written number, read each way its separators allow, is one of held.
func anyHeld(written string, held map[float64]bool) bool {
	return slices.ContainsFunc(readings(written), func(f float64) bool { return held[f] })
}
