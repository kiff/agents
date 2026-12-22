package main

import (
	"context"
	"fmt"
	"net/http"
)

// Step 9's people (kiff/tafs#294): a taf shared with the account's Support
// group is used by Maria, an editor, and Luis, a viewer, each signed in with
// their own session and phone key. Each sees only their own use of it: their
// own calls in KIFF's activity, and in Needs you their own holds and those
// they may answer. The admin sees everything. The test makes the taf itself,
// on tafs cloud, so the people's runs carry their own run grants, and removes
// it after.

// someone is one of step 9's people, signed in as -people-signin left them.
type someone struct {
	name  string
	cloud *client // tafs cloud, with their session
}

// allowAIUse gives the person's own AI-use consent on tafs cloud, as they
// would in the app on first use, when they haven't for the current words:
// tafs cloud refuses their messages to the taf until they do ("Allow AI use
// first"). A new sign-in starts without it, and a new version of the words
// asks again. It's their session's own yes, through the app's route; a yes
// already given is left as it is.
func allowAIUse(ctx context.Context, p *someone, logf func(string, ...any)) error {
	got, err := p.cloud.Do(ctx, http.MethodGet, "/v1/me/ai-consent", nil)
	if err != nil || got.Err() != nil {
		return fmt.Errorf("reading %s's AI-use consent: %v %v", p.name, err, got.Err())
	}
	consent, _ := got.Body["consent"].(map[string]any)
	if given, _ := consent["given"].(bool); given {
		return nil
	}
	version, _ := consent["version"].(string)
	if version == "" {
		return fmt.Errorf("tafs cloud named no AI-use consent version for %s: %s", p.name, oneLine(got.Raw))
	}
	set, err := p.cloud.Do(ctx, http.MethodPost, "/v1/me/ai-consent", map[string]any{"version": version})
	if err != nil || set.Err() != nil {
		return fmt.Errorf("allowing AI use as %s: %v %v", p.name, err, set.Err())
	}
	logf("%s allowed AI use, as themselves, for the consent's words %s", p.name, version)
	return nil
}

func bearerAuth(token string) func(*http.Request, []byte) {
	return func(req *http.Request, _ []byte) { req.Header.Set("Authorization", "Bearer "+token) }
}
