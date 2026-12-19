package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/kiff/agents/cmd/internal/testaccount"
)

// enrolMost is the longest line -enrol reads as a connector key.
const enrolMost = 4096

// enrolWith enrols the test phone with planque on a connector key a person minted. KIFF refuses the mint to a session
// that holds a test key (test_key_route), so on a proof test account a person mints it, as an admin, and hands it
// straight to this on standard input. The key is checked with KIFF to be a connector key alone, on the phone's own
// account, before planque sees it. It's never printed, written or kept, and an error never carries it. An unused
// connector key stops working after 15 minutes, so this runs right after the mint. A phone planque already takes uses
// nothing: the key is left unused, to lapse.
func enrolWith(ctx context.Context, kiffAPI string, p *testaccount.Phone, in io.Reader, hc *http.Client, say io.Writer) error {
	// One line of at most 4 KiB: a longer one is refused whole, never sent to KIFF cut short.
	line, err := bufio.NewReader(io.LimitReader(in, enrolMost+1)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("reading the connector key: %v", err)
	}
	if len(line) > enrolMost {
		return errors.New("the line on standard input is longer than a connector key: nothing is sent")
	}
	key := strings.TrimSpace(line)
	if key == "" || strings.ContainsAny(key, " \t") {
		return errors.New("no connector key on standard input (one line, the key alone)")
	}
	kiffKey := &client{Base: strings.TrimRight(kiffAPI, "/"), HTTP: hc,
		Auth: func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+key) }}
	me, err := kiffKey.Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil {
		return errors.New("asking KIFF who the key is: the request failed")
	}
	if me.Err() != nil {
		return fmt.Errorf("KIFF doesn't take the key (%d): mint a connector key and run this within 15 minutes", me.Status)
	}
	roles := []string{}
	if rs, ok := me.Body["roles"].([]any); ok {
		for _, r := range rs {
			s, _ := r.(string)
			roles = append(roles, s)
		}
	}
	if len(roles) != 1 || !slices.Contains(roles, "connector") {
		return fmt.Errorf("the key holds roles %v, not the connector role alone: nothing is sent to planque", roles)
	}
	if tenant, _ := me.Body["tenant_id"].(string); tenant != p.Tenant {
		return errors.New("the key is another account's, not the test phone's: nothing is sent to planque")
	}
	a, err := p.Planque.Do(ctx, http.MethodGet, p.AccountPath()+"/grants", nil)
	if err != nil {
		return fmt.Errorf("reading planque: %v", err)
	}
	switch {
	case a.Status == http.StatusOK:
		fmt.Fprintln(say, "the phone is already enrolled with planque: the key is left unused, and lapses in 15 minutes")
		return nil
	case a.Status != http.StatusForbidden:
		return fmt.Errorf("planque doesn't take the test phone (another phone enrolled for this account?): %d", a.Status)
	}
	a, err = p.Planque.Do(ctx, http.MethodPost, p.AccountPath()+"/enrolment", map[string]string{"connector_key": key})
	if err != nil {
		return errors.New("enrolling the phone with planque: the request failed")
	}
	if a.Err() != nil {
		return fmt.Errorf("planque refused the enrolment (%d)", a.Status)
	}
	fmt.Fprintln(say, "the phone is enrolled with planque on the connector key")
	return nil
}
