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
// Moved from 15 Dec 2026: the Coach that writes its notices as lines ships
// with an Upgrade that hasn't come, and every Coach on an account still
// writes text, so the old date refused every rules notice it sent.
var TextOnlyUntil = time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)

// now is show's clock, for the rollover.
var now = time.Now

var langCode = regexp.MustCompile(`^[a-z]{2}$`)

// noticeLang is a rules notice's lang: the language its text is written in, as
// tafs codes it ("de", "pt-BR", "zh-Hant", "sr-Latn"). tafs cloud writes the
// notice's gate lines in it, and takes only a code it has; without one they
// come in the account's language, English inside German (23 Dec).
var noticeLang = regexp.MustCompile(`^[a-z]{2}(-[A-Z][A-Za-z]{1,3})?$`)

// checkNoticeLang says what's wrong with a notice's lang, or nil: none, or a
// language code as tafs writes them.
func checkNoticeLang(lang string) error {
	if lang != "" && !noticeLang.MatchString(lang) {
		return fmt.Errorf("lang is the language the notice is written in: a tafs language code, such as de or pt-BR")
	}
	return nil
}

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
	if len(c.Lines) == 0 && ruleLines(c.Rules) > 0 {
		return ruleRows(c)
	}
	if len(c.Lines) == 0 {
		if len(c.Rules) > 0 && !now().Before(TextOnlyUntil) {
			return fmt.Errorf("a rules notice sends lines: [{text, kept: card|connection|kiff|instructions, tools?, what?}] and lang, and no text: show writes the text")
		}
		if err := checkNoticeLang(c.Lang); err != nil {
			return err
		}
		if err := rowEachRule(c); err != nil {
			return err
		}
		return payFiguresHeld(c.Rules, c.Text, nil)
	}
	// A definition with no endings (written before them, until its next
	// Upgrade) is never offered lines, and a notice sent with them anyway is
	// shown, not refused: refused, it left the owner a "your OK" with no card,
	// and the confirm agreeing to it unmade (Eval 44452262404). Its own text
	// when it has one, then its lines' words under it, one a row, with no
	// endings: a line is never dropped (textOnly).
	if len(t.keptWords) == 0 {
		if err := textOnly(c); err != nil {
			return err
		}
		if err := rowEachRule(c); err != nil {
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
	if err := checkNoticeLang(c.Lang); err != nil {
		return err
	}
	// The endings are kept by two letters ("pt" for pt-BR too).
	words, ok := t.keptWords[c.Lang[:min(2, len(c.Lang))]]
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
	// A line naming two tools is one row for two rules: each rule gets its own.
	if err := rowEachRule(c); err != nil {
		return err
	}
	return payFiguresHeld(c.Rules, c.Text, c.Lines)
}

// ruleLines is how many of a notice's rules carry their own line.
// ownTextSetAside is whether c is a rules notice whose rules carry their lines
// and that was sent with a text of its own, which ruleRows sets aside.
func ownTextSetAside(c Component) bool {
	return c.Type == "notice" && len(c.Lines) == 0 && ruleLines(c.Rules) > 0 && c.Text != ""
}

// SetAsideNote is what show adds to its answer for a notice whose own text it set aside.
const SetAsideNote = "; its text was written from the rules' lines, and the text sent with it was set aside: a notice whose rules carry their lines sends no text"

func ruleLines(rules []Rule) int {
	n := 0
	for _, r := range rules {
		if strings.TrimSpace(r.Line) != "" {
			n++
		}
	}
	return n
}

// ruleRows writes a rules notice's text from its rules' own lines, one a row,
// in the rules' order: a notice whose rules carry their lines has a row for
// each rule by construction, so an Agree under it is never blind. Every rule
// carries one, or none does; the notice has no lines of its own. A text sent
// beside the rules' lines is set aside, never drawn: the rows are written from
// the lines alone, and the result tells Coach (ownTextSetAside). Refused, it
// left the confirm agreeing to it unmade, a failed step the owner saw, though
// the rules were whole (Eval 49471342987's intros-hold).
func ruleRows(c *Component) error {
	if n := ruleLines(c.Rules); n < len(c.Rules) {
		return fmt.Errorf("every rule carries its line, or none does: %d of %d rules have one", n, len(c.Rules))
	}
	if err := checkNoticeLang(c.Lang); err != nil {
		return err
	}
	rows := make([]string, 0, len(c.Rules))
	for i, r := range c.Rules {
		line := strings.TrimSpace(r.Line)
		if n := utf8.RuneCountInString(line); n > MaxLine {
			return fmt.Errorf("rule %d: line is 1 to %d characters", i+1, MaxLine)
		}
		if markupLike.MatchString(r.Line) {
			return fmt.Errorf("rule %d: line is plain words on one line, no markup", i+1)
		}
		rows = append(rows, line)
	}
	c.Text = strings.Join(rows, "\n")
	if utf8.RuneCountInString(c.Text) > MaxText {
		return fmt.Errorf("the rules' lines come to more than %d characters: shorter lines", MaxText)
	}
	if err := rowEachRule(c); err != nil {
		return err
	}
	return payFiguresHeld(c.Rules, c.Text, nil)
}

// textOnly shows a notice sent with lines to a definition with no endings in
// the form that definition takes: its own text, then the lines' words under it,
// one a row, each checked as a line is. A line is never dropped: sent beside a
// lead-in, the lines were, and the owner read the lead-in alone over the
// rules' Agree (5 Dec). Lines and lang go.
func textOnly(c *Component) error {
	text := make([]string, 0, len(c.Lines)+1)
	if own := strings.TrimSpace(c.Text); own != "" {
		text = append(text, own)
	}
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
	// Its lang stays: tafs cloud writes the gate lines in it.
	c.Lines = nil
	return nil
}

// rowEachRule checks that a rules notice written as its own text has a row for
// each rule: the apps draw the text alone, so a rule without a row is never
// seen, and an Agree under it is blind. Rows are counted, never read; tafs
// cloud refuses the Agree by the same count.
func rowEachRule(c *Component) error {
	rows := 0
	for _, r := range strings.Split(c.Text, "\n") {
		if strings.TrimSpace(r) != "" {
			rows++
		}
	}
	if rows < len(c.Rules) {
		return fmt.Errorf("a rules notice's text has a row for each rule, one rule a line: %d rules, %d rows", len(c.Rules), rows)
	}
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
// test purchase: "At most 5 EUR a purchase and 15 EUR a day" over a pay's rules carrying only a count). A figure written
// as money (beside its currency) is held only by an amount's limit, in the Card's units or a hundredth of them (5 for
// 500 cents); a plain number only by a count's limit or KIFF's own count.
//
// A pay's delivery address is written as the owner gave it, on one of its lines (a Card line naming the pay, or, with
// no lines, a line of the text): its first line, postcode and city, and its name, second line and region when given,
// each as its own words, with no letter, digit or currency beside it. Else the notice is refused naming the field. Its
// words are cut from that line alone before any figure is read, so a street's number never holds a figure no rule
// carries, and a postcode's number elsewhere is a figure like any other.
//
// It also refuses a pay's notice that leaves out one of the pay's own limits: the owner agrees to the purchase rule by
// its words, so each figure the Card will hold is written (3 Dec, a Card revision: "The Card's limits don't change",
// with no figure, reached Agree). A limit of 0 is the rule's mode, said in words, and needn't be. Each limit is written
// on a Card line that names the pay (with lines), an amount as money and a count as a plain number, so a count of 5
// never writes a limit of 5 euros.
func payFiguresHeld(rules []Rule, text string, lines []Line) error {
	pay := ""
	var payRule Rule
	money := map[float64]bool{}
	plain := map[float64]bool{kiffsCount: true}
	for _, r := range rules {
		if pay == "" && checkoutPay.MatchString(strings.ToLower(strings.TrimSpace(r.Tool))) {
			pay, payRule = r.Tool, r
		}
		for _, l := range r.Limits {
			if l.Limit == nil {
				continue
			}
			if sumPattern.MatchString(l.Quantity) {
				money[float64(*l.Limit)], money[float64(*l.Limit)/100] = true, true
			} else {
				plain[float64(*l.Limit)] = true
			}
		}
	}
	if pay == "" {
		return nil
	}
	// The pay's own lines: its Card lines with lines, else the text's lines.
	var own []string
	if len(lines) > 0 {
		for _, l := range lines {
			if l.Kept == KeptCard && slices.Contains(l.Tools, pay) {
				own = append(own, l.Text)
			}
		}
	} else {
		own = strings.Split(text, "\n")
	}
	if a := payRule.DeliverTo; a != nil {
		at, err := addressLine(pay, a, own)
		if err != nil {
			return err
		}
		cut := cutAddress(a, own[at])
		text = strings.Replace(text, own[at], cut, 1)
		own[at] = cut
	}
	for _, f := range figuresIn(text) {
		if held := map[bool]map[float64]bool{true: money, false: plain}[f.money]; !anyHeld(f.written, held) {
			return fmt.Errorf("the notice says %s, but no rule carries it: %s pays a checkout, and its purchase rule is drafted from the rules, so a figure only the words give is held by nothing (an amount by an amount's limit, a count by a count's). "+
				"Put each of its limits in %s's rules (each purchase: sum(amount), call; a day's amount: sum(amount), calendar_day; a day's purchases: count, calendar_day; an hour's: count, rolling_1h; each over refuse), in the Card's units, and show the notice again", f.written, pay, pay)
		}
	}
	missing := "the notice doesn't say"
	if len(lines) > 0 {
		missing = "no Card line naming " + pay + " says"
	}
	written := figuresIn(strings.Join(own, "\n"))
	for _, l := range payRule.Limits {
		if l.Limit == nil || *l.Limit == 0 {
			continue
		}
		isMoney := sumPattern.MatchString(l.Quantity)
		held, as := map[float64]bool{float64(*l.Limit): true}, "a plain number"
		if isMoney {
			held, as = map[float64]bool{float64(*l.Limit) / 100: true, float64(*l.Limit): true}, "money, beside its currency"
		}
		if !slices.ContainsFunc(written, func(f figure) bool { return f.money == isMoney && anyHeld(f.written, held) }) {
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

const currencies = `€|\$|£|\b(?:eur|usd|gbp)`

var (
	currencyBefore = regexp.MustCompile(`(?i)(?:` + currencies + `)\s?$`)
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

// addressPattern matches a field as its own words in a notice, whatever its case and however its spaces are written:
// no letter, digit or currency touches it on either side (RE2 has no lookaround, so the edges are matched as groups 1
// and 2 and kept when it's cut).
func addressPattern(value string) *regexp.Regexp {
	words := strings.Fields(value)
	for i, w := range words {
		words[i] = regexp.QuoteMeta(w)
	}
	edge := `[^\p{L}\p{N}€$£]`
	return regexp.MustCompile(`(?i)(^|` + edge + `)` + strings.Join(words, `[\s\x{00a0}\x{202f}]+`) + `(` + edge + `|$)`)
}

// addressAt are the places line writes a field as its own words, with no currency word beside it: [start, end) of
// the field itself.
func addressAt(f addressField, line string) [][2]int {
	var out [][2]int
	for _, at := range addressPattern(f.value).FindAllStringSubmatchIndex(line, -1) {
		if !currencyBefore.MatchString(line[:at[3]]) && !currencyAfter.MatchString(line[at[4]:]) {
			out = append(out, [2]int{at[3], at[4]})
		}
	}
	return out
}

// addressWritten says whether line writes a field as its own words, with no currency word beside it.
func addressWritten(f addressField, line string) bool { return len(addressAt(f, line)) > 0 }

// addressLine is the first of the pay's lines that writes each of its address's fields as given, or an error naming
// the first field the line that comes closest doesn't write.
func addressLine(pay string, a *Address, lines []string) (int, error) {
	fields := addressFields(a)
	most, missing := 0, fields[0]
	for i, line := range lines {
		written, first := 0, addressField{}
		for _, f := range fields {
			if addressWritten(f, line) {
				written++
			} else if first.name == "" {
				first = f
			}
		}
		if written == len(fields) {
			return i, nil
		}
		if written > most {
			most, missing = written, first
		}
	}
	return -1, fmt.Errorf("the notice doesn't write %s's delivery address as the owner gave it: its %s, %q, isn't in the words of a line naming %s. "+
		"The owner agrees to where purchases go by the notice, so one Card line naming %s writes the address as deliver_to has it (line1, postal_code and city, and name, line2 and region when given), and show the notice again", pay, missing.name, missing.value, pay, pay)
}

// cutAddress takes a delivery address out of the line that writes it, so its numbers are never read as figures: each
// field once, where it's written as its own words nearest the address's first line, never a figure elsewhere on the
// line that only equals a postcode or a city.
func cutAddress(a *Address, line string) string {
	fields := addressFields(a)
	if len(fields) == 0 {
		return line
	}
	anchor := -1
	if at := addressAt(addressField{"line1", a.Line1}, line); len(at) > 0 {
		anchor = at[0][0]
	}
	var spans [][2]int
	for _, f := range fields {
		best := [2]int{-1, -1}
		for _, at := range addressAt(f, line) {
			if slices.ContainsFunc(spans, func(s [2]int) bool { return at[0] < s[1] && s[0] < at[1] }) {
				continue
			}
			if best[0] < 0 || anchor >= 0 && abs(at[0]-anchor) < abs(best[0]-anchor) {
				best = at
			}
		}
		if best[0] >= 0 {
			spans = append(spans, best)
		}
	}
	slices.SortFunc(spans, func(x, y [2]int) int { return y[0] - x[0] })
	for _, s := range spans {
		line = line[:s[0]] + " " + line[s[1]:]
	}
	return line
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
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
