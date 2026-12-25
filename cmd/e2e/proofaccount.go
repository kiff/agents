package main

// The one test account a sentence may run on, whose refusal an error is, and what an error may say on a public log.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/kiff/agents/cmd/internal/testaccount"
	"github.com/kiff/agents/tool/kiff"
)

// oursRefused is how KIFF, planque and tafs cloud refuse the runner's own
// identity: a 401 or a 403, or a code that names the caller's session, key,
// device or signature. Its session ending or its key unpaired is ours to
// mend, never the app's failure.
var oursRefused = regexp.MustCompile(`(?:^|[^0-9])(?:401|403)(?:[^0-9]|$)|\b(?:unauthenticated|unauthorized|forbidden|test_key_tenant|signature_(?:required|invalid|missing|unchecked)|device_session_required|passkey_not_this_session|view_only|critical_key_required)\b`)

// ours reports whether err is the runner's identity refused. Such a step
// ends the run as an error: shown and alerted on, never counted against the
// app, so a credential of ours never turns an app red.
func ours(err error) bool { return err != nil && oursRefused.MatchString(err.Error()) }

var (
	// emailLike and keyLike are what a why must never carry: KIFF refuses a
	// summary with a credential in it, and the summary is shown on a console.
	emailLike = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+`)
	keyLike   = regexp.MustCompile(`\b[A-Za-z0-9_\-]*[0-9][A-Za-z0-9_\-]*[A-Za-z][A-Za-z0-9_\-]{14,}\b|\b[A-Za-z0-9_\-]*[A-Za-z][A-Za-z0-9_\-]*[0-9][A-Za-z0-9_\-]{14,}\b`)
	idLike    = regexp.MustCompile(`\b(?:grt|agt|tc|exc|drf|card)_[A-Za-z0-9]+\b`)
	urlLike   = regexp.MustCompile(`https?://\S+`)
)

// scrubWhy keeps a why to one line of at most 200 characters, with ids,
// keys, addresses and links taken out.
func scrubWhy(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	for _, re := range []*regexp.Regexp{urlLike, emailLike, idLike, keyLike} {
		s = re.ReplaceAllString(s, "<…>")
	}
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

func firstOf(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// weeklyAccount is the test account as a run reaches it: the owner's phone and session from the run's environment, and
// Coach's chat on tafs cloud. keyEnv is the sandbox key the run's app takes, or "" for an app connected by a sign-in. pin
// refuses any other account, before anything is changed.
func weeklyAccount(ctx context.Context, stdout *redacting, env func(string) string, keyEnv string, pin func(tenant string) error) (*test, *liveWeeklyChat, error) {
	cfg := config{log: stdout, phone: env("PROOF_PHONE_KEY"), session: env("PROOF_KIFF_SESSION"), setupKey: env("E2E_SETUP_KEY")}
	cfg.planque = firstOf(env("E2E_PLANQUE"), "https://planque.kiff.dev")
	cfg.cloud = firstOf(env("E2E_TAFS_CLOUD"), "https://cloud.tafs.kiff.dev")
	need := map[string]string{"PROOF_PHONE_KEY": cfg.phone, "PROOF_KIFF_SESSION": cfg.session}
	vendorKey := ""
	if keyEnv != "" {
		vendorKey = env(keyEnv)
		need[keyEnv] = vendorKey
	}
	for k, v := range need {
		if v == "" {
			return nil, nil, fmt.Errorf("%s is required", k)
		}
	}
	stdout.hide(vendorKey, "<the sandbox's key>")
	stdout.hide(cfg.session, "<the session>")
	hc := &http.Client{Timeout: 60 * time.Second}
	t := &test{cfg: cfg, out: stdout, hc: hc, run: time.Now().UTC().Format("0102-150405") + "-" + firstOf(env("GITHUB_RUN_ATTEMPT"), "1")}
	pk, err := testaccount.ParsePhone(cfg.phone)
	if err != nil {
		return nil, nil, err
	}
	t.pk = pk
	me, err := testaccount.KIFFSession(kiff.APIURL, cfg.session, "", pk, hc).Do(ctx, http.MethodGet, "/v1/me", nil)
	if err != nil || me.Err() != nil {
		return nil, nil, fmt.Errorf("KIFF didn't take the proof phone's session: %v %v", err, me.Err())
	}
	t.tenant, _ = me.Body["tenant_id"].(string)
	stdout.hide(t.tenant, "<the account>")
	if err := pin(t.tenant); err != nil {
		return nil, nil, fmt.Errorf("nothing was done: %w", err)
	}
	t.kiff = testaccount.KIFFSession(kiff.APIURL, cfg.session, t.tenant, pk, hc)
	t.phone = testaccount.NewPhone(pk, cfg.planque, t.tenant, hc)
	t.phone.VendorKey = vendorKey
	if t.phone.Device, err = testaccount.ThisDevice(ctx, t.kiff); err != nil {
		return nil, nil, err
	}
	return t, &liveWeeklyChat{t: t}, nil
}
