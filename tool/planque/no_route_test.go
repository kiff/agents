package planque

import (
	"regexp"
	"strings"
	"testing"
)

// The tool that connects apps sends no app's job to an address of ours. It told every chat that a refund at one app goes on a
// new sign-in at that app's own server, and somebody who had the app connected was asked to sign in to it a second time.
func TestTheToolHasNoRouteForOneApp(t *testing.T) {
	spec := New("https://planque.example", "account-example", "test-own-key", nil).Spec()
	words := spec.Description + string(spec.InputSchema)
	if at := regexp.MustCompile(`https?://[a-z0-9.-]+`).FindString(words); at != "" {
		t.Errorf("the tool's words send Coach to %s", at)
	}
	if !strings.Contains(spec.Description, "Someone who is signed in to an app isn't asked to sign in again") {
		t.Error("the tool's words don't say to use the connection the account has")
	}
}
