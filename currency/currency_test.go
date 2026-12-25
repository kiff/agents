package currency

import "testing"

func TestPlacesAreISO4217s(t *testing.T) {
	// Rupiah, dinar and lek are written without decimals where they're used, and have them all the same.
	for code, want := range map[string]int{"JPY": 0, "krw": 0, "ISK": 0, "EUR": 2, "HUF": 2, "IDR": 2, "RSD": 2, "ALL": 2, "KWD": 3, "tnd": 3, "IQD": 3} {
		if got := Places(code); got != want {
			t.Errorf("%s has %d places, want %d", code, got, want)
		}
	}
}

func TestACodeIsACurrencys(t *testing.T) {
	for in, want := range map[string]string{"eur": "EUR", " JPY ": "JPY", "Kwd": "KWD"} {
		if got, ok := Code(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "€", "yen", "EURO", "ZZZ", "12"} {
		if got, ok := Code(in); ok {
			t.Errorf("%q was taken for %q", in, got)
		}
	}
	for m, places := range map[*map[string]bool]int{&whole: 0, &thousandths: 3} {
		for code := range *m {
			if c, ok := Code(code); !ok || Places(c) != places {
				t.Errorf("%s: %q %v, %d places", code, c, ok, Places(code))
			}
		}
	}
}

// An amount as a person writes it, counted in the currency's smallest unit and written back.
func TestAnAmountIsCountedInItsSmallestUnit(t *testing.T) {
	for _, c := range []struct {
		amount, code string
		units        int64
		back         string
	}{{"30", "EUR", 3000, "30.00 EUR"}, {"0.3", "EUR", 30, "0.30 EUR"}, {"3000", "JPY", 3000, "3000 JPY"}, {"30.5", "KWD", 30500, "30.500 KWD"}, {"0.05", "USD", 5, "0.05 USD"}} {
		if n, ok := Units(c.amount, c.code); !ok || n != c.units || Amount(n, c.code) != c.back {
			t.Errorf("%s %s: %d %v %s", c.amount, c.code, n, ok, Amount(n, c.code))
		}
	}
	for _, bad := range []string{"", ".5", "5.", "1,5", "1 000", "1e3", "-1", "0.001", "٣٠"} {
		if n, ok := Units(bad, "EUR"); ok {
			t.Errorf("%q was read as %d", bad, n)
		}
	}
}
