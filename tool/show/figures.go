package show

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/kiff/agents/currency"
	"github.com/kiff/agents/tool"
)

// ownFigures takes the agent's mark off each limit whose figure is its person's: they typed it, or it's from the way they picked
// where the agent offered more than one (chose, tool.ChoseFrom), by its number or by the words that asked quotes from it, since a
// way may say "once a week". Read back as the agent's suggestion, a figure of theirs would be a line that isn't true. No word is
// read for what it means. A figure that was put to them alone, and that they said yes to, stays marked.
func ownFigures(rules []Rule, typed, chose string) {
	theirs := typed + "\n" + chose
	said := map[bool]map[int64]bool{} // by whether a figure may have three places
	for _, r := range rules {
		for j := range r.Limits {
			l := &r.Limits[j]
			if !l.Suggested {
				continue
			}
			picked := tool.Holds(tool.Joined(chose), l.Asked)
			// The agent's own idea is from no words of theirs. Left on, they'd stand beside its figure wherever the same number
			// happens to be in what they typed, once the mark is taken off below.
			l.Asked = ""
			if l.Most == nil {
				continue
			}
			most, three := thousandths(*l.Most, l.Currency)
			if said[three] == nil {
				said[three] = figuresIn(theirs, three)
			}
			if picked || said[three][most] {
				l.Suggested = false
			}
		}
	}
}

// thousandths is most, in code's smallest unit, as figuresIn reads a number, and whether one in code may have three places. Each
// is in its own units: a count is whole, and so is yen; a Kuwaiti dinar has thousandths; most money has hundredths. Each is
// read one way: "10000 customers" is no 100 euros, and no 100 dinars.
func thousandths(most int64, code string) (n int64, three bool) {
	switch places := currency.Places(code); {
	case code == "" || places == 0:
		return most * 1000, false
	case places == 3:
		return most, true
	}
	return most * 10, false
}

// theirFigures finds each sum of money that its person never gave: it stands neither in what they typed, nor in a choice they tapped,
// nor on a Card they signed (tool.GaveFrom), and the agent doesn't say that it's its own. A hundredth of what they said, or a hundred
// times it, is so refused before anybody reads a card. Only numbers are compared, so one they said in letters has none to hold: the
// agent quotes those words of theirs (asked), and they read the amount on the card beside them.
func theirFigures(rules []Rule, gave string, f *faults) {
	for i, r := range rules {
		for j, l := range r.Limits {
			l.isTheirs(fmt.Sprintf("limit %d of rule %d (%s)", j+1, i+1, r.Tool), gave, f)
		}
	}
}

// isTheirs is theirFigures for one limit, which at names.
func (l Limit) isTheirs(at, gave string, f *faults) {
	if l.Of == "count" || l.Currency == "" || l.Currency == noCurrency || l.Most == nil || l.Suggested || len(figuresIn(l.Asked, false)) == 0 && tool.Holds(tool.Joined(gave), l.Asked) {
		return
	}
	most, three := thousandths(*l.Most, l.Currency)
	if !figuresIn(gave, three)[most] {
		f.add(at, fmt.Sprintf("amount is %s, and that number is neither in what the owner typed here, nor in a choice they tapped, nor on what the taf has today. "+
			"Write the figure they gave, as they gave it. If it's yours, say so with suggested; if they said it in letters, copy their words into asked", currency.Amount(*l.Most, l.Currency)))
	}
}

// figuresIn are the numbers written in text, in thousandths, in any script's digits. A mark before one or two last digits is a
// decimal one (99.50, 99,5); any other parts thousands (1,000, 1.000, 1 000). In a currency with three places, a mark before
// three last digits is either (99.500, 1,000), so it's read both ways.
func figuresIn(text string, three bool) map[int64]bool {
	out := map[int64]bool{}
	var digits strings.Builder
	last := -1 // how many digits stood before the last mark
	mark := false
	end := func() {
		if n := digits.String(); n != "" && len(n) <= 15 {
			after := len(n) - last
			if last < 0 || after > 3 {
				after = 0
			}
			if after == 3 {
				if v, err := strconv.ParseInt(n, 10, 64); err == nil && three {
					out[v] = true
				}
				after = 0
			}
			if v, err := strconv.ParseInt(n+strings.Repeat("0", 3-after), 10, 64); err == nil {
				out[v] = true
			}
		}
		digits.Reset()
		last, mark = -1, false
	}
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Nd, r):
			if mark {
				last, mark = digits.Len(), false
			}
			digits.WriteByte(digitOf(r))
		case digits.Len() > 0 && !mark && strings.ContainsRune(".,'’٫٬\u00a0\u202f", r):
			mark = true
		default:
			end()
		}
	}
	end()
	return out
}

// digitOf is a decimal digit of any script as '0' to '9': each script's stand in order from its zero.
func digitOf(r rune) byte {
	n := byte('0')
	for n < '9' && unicode.Is(unicode.Nd, r-1) {
		r, n = r-1, n+1
	}
	return n
}
