package show

import (
	"strconv"
	"strings"
	"unicode"
)

// ownFigures takes the agent's mark off each limit whose figure the owner typed themselves: read back as the agent's
// suggestion, a figure of theirs would be a line that isn't true. Only the figure is compared, in its currency's units;
// no word of theirs is read. A figure they picked from the agent's options stays marked.
func ownFigures(rules []Rule, typed string) {
	var said map[int64]bool
	for _, r := range rules {
		for j := range r.Limits {
			l := &r.Limits[j]
			if !l.Suggested || l.Most == nil {
				continue
			}
			if said == nil {
				said = figuresIn(typed)
			}
			// said is in hundredths, as most money is. A count is whole, and so is yen; a Kuwaiti dinar has thousandths. Each is
			// read one way: "10000 customers" is no 100 euros, and no 100 dinars.
			figure, most := *l.Most, *l.Most
			switch {
			case l.Currency == "" || noHundredths[strings.ToUpper(l.Currency)]:
				figure = most * 100
			case thousandths[strings.ToUpper(l.Currency)]:
				if figure = most / 10; most%10 != 0 {
					continue // finer than what's read of their words
				}
			}
			if said[figure] {
				l.Suggested = false
			}
		}
	}
}

// noHundredths are ISO 4217's currencies with no minor unit: their amounts are whole.
var noHundredths = map[string]bool{"BIF": true, "CLP": true, "DJF": true, "GNF": true, "ISK": true, "JPY": true, "KMF": true, "KRW": true, "PYG": true,
	"RWF": true, "UGX": true, "UYI": true, "VND": true, "VUV": true, "XAF": true, "XOF": true, "XPF": true}

// thousandths are its currencies with three places.
var thousandths = map[string]bool{"BHD": true, "IQD": true, "JOD": true, "KWD": true, "LYD": true, "OMR": true, "TND": true}

// figuresIn are the numbers written in text, in hundredths, in any script's digits. A mark before one or two last digits is a
// decimal one (99.50, 99,5); any other parts thousands (1,000, 1.000, 1 000).
func figuresIn(text string) map[int64]bool {
	out := map[int64]bool{}
	var digits strings.Builder
	last := -1 // how many digits stood before the last mark
	mark := false
	end := func() {
		if n := digits.String(); n != "" && len(n) <= 15 {
			after := len(n) - last
			if last < 0 || after > 2 {
				after = 0
			}
			if v, err := strconv.ParseInt(n+strings.Repeat("0", 2-after), 10, 64); err == nil {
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
