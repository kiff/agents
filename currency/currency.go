// Package currency is what a currency's amounts look like: whether a code is one, and how many places its amounts have.
package currency

import (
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

// Code is a currency's ISO 4217 code in capitals, and whether there is such a currency.
func Code(s string) (string, bool) {
	u, err := iso.ParseISO(strings.TrimSpace(s))
	if err != nil {
		return "", false
	}
	return u.String(), true
}
