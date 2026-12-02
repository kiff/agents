package testaccount

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// KIFF's store.plans says whether Solo's tiers are sold: Solo alone while the switch is off (an account on a tier also
// sees its own), Solo, Plus and Max while it's on. The run's expectation fails it only when the two disagree.
func TestCheckSoloTiers(t *testing.T) {
	answer := func(ids ...string) string {
		var rows []string
		for _, id := range ids {
			rows = append(rows, fmt.Sprintf(`{"id":%q}`, id))
		}
		return `{"store":{"plans":[` + strings.Join(rows, ",") + `]}}`
	}
	for _, c := range []struct {
		body, expect string
		fails        bool
		said         string
	}{
		{answer("solo"), "off", false, "off, as E2E_SOLO_TIERS says"},
		{answer("solo", "plus"), "off", false, "off, as E2E_SOLO_TIERS says"}, // an account already on Plus sees its own row
		{answer("solo", "plus", "max"), "on", false, "on, as E2E_SOLO_TIERS says"},
		{answer("solo", "plus", "max"), "off", true, ""},
		{answer("solo"), "on", true, ""},
		{answer("solo"), "", false, "E2E_SOLO_TIERS unset"},
		{`{}`, "", false, "lists no plans"},
		{`{}`, "off", true, ""},
		{answer("solo"), "yes", true, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/me/usage" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(c.body))
		}))
		var said []string
		err := CheckSoloTiers(context.Background(), &Client{Base: srv.URL, HTTP: srv.Client(), Auth: func(*http.Request, []byte) {}}, c.expect,
			func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) })
		srv.Close()
		if c.fails != (err != nil) || !c.fails && !strings.Contains(strings.Join(said, " "), c.said) {
			t.Errorf("%s, expect %q: err %v, said %v", c.body, c.expect, err, said)
		}
	}
}
