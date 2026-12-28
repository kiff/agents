// Package currency is what a currency's amounts look like: whether a code is one, and how many places its amounts have.
package currency

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	iso "golang.org/x/text/currency"
)

// whole are ISO 4217's currencies with no minor unit: their amounts are whole.
var whole = map[string]bool{"BIF": true, "CLP": true, "DJF": true, "GNF": true, "ISK": true, "JPY": true, "KMF": true, "KRW": true, "PYG": true,
	"RWF": true, "UGX": true, "UYI": true, "VND": true, "VUV": true, "XAF": true, "XOF": true, "XPF": true}

// thousandths are its currencies with three places.
var thousandths = map[string]bool{"BHD": true, "IQD": true, "JOD": true, "KWD": true, "LYD": true, "OMR": true, "TND": true}

// Places is how many decimals an amount in the currency has: 0 for yen, 3 for a Kuwaiti dinar, 2 for most, by ISO 4217 and not
// by how a country writes its prices.
func Places(code string) int {
	switch c := strings.ToUpper(code); {
	case whole[c]:
		return 0
	case thousandths[c]:
		return 3
	}
	return 2
}

var amountPattern = regexp.MustCompile(`^([0-9]{1,15})(?:\.([0-9]+))?$`)

// Units is an amount as a person writes it in digits (30, 30.50), counted exactly in code's smallest unit: 3000 and 3050 of a
// euro, 30 of a yen, 30000 of a dinar. ok is false for one that isn't written so, or has more places than the currency.
func Units(amount, code string) (n int64, ok bool) {
	m := amountPattern.FindStringSubmatch(amount)
	places := Places(code)
	if m == nil || len(m[2]) > places {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1]+m[2]+strings.Repeat("0", places-len(m[2])), 10, 64)
	return n, err == nil
}

// Amount is n of code's smallest unit as Units reads it, with its currency: 30.00 EUR, 30 JPY.
func Amount(n int64, code string) string {
	s, places := strconv.FormatInt(n, 10), Places(code)
	if places > 0 {
		s = strings.Repeat("0", max(0, places+1-len(s))) + s
		s = s[:len(s)-places] + "." + s[len(s)-places:]
	}
	return s + " " + code
}

// Code is a currency's ISO 4217 code in capitals, and whether there is such a currency.
func Code(s string) (string, bool) {
	u, err := iso.ParseISO(strings.TrimSpace(s))
	if err != nil {
		return "", false
	}
	return u.String(), true
}

// Sums are the figures of the money totals and caps in a Card, as KIFF answers one: each limit or max of a sum, with the unit it's in, as
// Amount writes it. A count has no unit, and is none.
func Sums(card []byte) (out []string) {
	type figure struct {
		Quantity, Unit string
		Limit, Max     int64
	}
	var c struct {
		Grants []struct {
			PerAction []figure `json:"per_action_max"`
		}
		Aggregates []figure
	}
	if json.Unmarshal(card, &c) != nil {
		return nil
	}
	all := c.Aggregates
	for _, g := range c.Grants {
		all = append(all, g.PerAction...)
	}
	for _, f := range all {
		if code, ok := Code(f.Unit); ok && strings.HasPrefix(f.Quantity, "sum(") {
			out = append(out, Amount(max(f.Limit, f.Max), code))
		}
	}
	return out
}
