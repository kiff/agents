package infra

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// e2e-signin.sh on the test stack, with go and gh faked on the PATH and HOME in a temporary folder, so no real key is
// made, no sign-in is run and no secret is set: what the sign-in is given and which secrets it sets are read from the
// fakes' notes.
func runSignin(t *testing.T, step string, keys string, files map[string]string, env ...string) (string, string, error) {
	t.Helper()
	bin, home := t.TempDir(), t.TempDir()
	notes := filepath.Join(t.TempDir(), "notes")
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(keys, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tool := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// go: -phone-key and -approval-key write a key to their file; -signin notes whether E2E_APPROVAL_KEY reached it
	// (and whether it's on its command line), then writes three lines.
	tool("go", `case "$*" in
*-phone-key*) eval "f=\${$#}"; echo phone >"$f" ;;
*-approval-key*) eval "f=\${$#}"; echo approval >"$f" ;;
*-signin*) echo "approval env: ${E2E_APPROVAL_KEY:-none}" >>"$NOTES"; echo "args: $*" >>"$NOTES"
	shift 3
	case "${CLAIM:-}" in
	fails) printf 'session\n\nphonekey\n' >"$1"; exit 1 ;;
	kept) printf 'session\n\nphonekey\n' >"$1" ;;
	*) printf 'session\nsetup\nphonekey\n' >"$1" ;;
	esac ;;
*-setup-key*) echo "setup-key with session ${E2E_KIFF_SESSION:-none} phone ${E2E_PHONE_KEY:-none}" >>"$NOTES"; eval "f=\${$#}"; echo setupkey >"$f" ;;
esac
`)
	tool("gh", `echo "secret: $3 $*" >>"$NOTES"; cat >/dev/null
`)
	cmd := exec.Command("sh", "e2e-signin.sh", step)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "HOME="+home, "NOTES="+notes,
		"E2E_SECRETS_ENV=test", "E2E_KEYS="+keys, "E2E_TENANT=tnt_test")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	b, _ := os.ReadFile(notes)
	return string(out), string(b), err
}

// key makes the approval key beside the phone key, and keeps either that's already there.
func TestSigninKeyMakesTheApprovalKeyToo(t *testing.T) {
	keys := t.TempDir()
	if out, _, err := runSignin(t, "key", keys, map[string]string{"phone.key": "kept\n"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(keys, "phone.key")); string(b) != "kept\n" {
		t.Errorf("the phone key already there was overwritten: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(keys, "approval.key")); string(b) != "approval\n" {
		t.Errorf("no approval key made: %q", b)
	}
}

// The sign-in carries the approval key in its environment, never on its command line, and sets it as the secret
// beside the other three. Without one, it's refused before any sign-in starts: the session would be view-only, and a
// view-only session is never handed Setup's claim.
func TestSigninCarriesTheApprovalKey(t *testing.T) {
	keys := t.TempDir()
	out, notes, err := runSignin(t, "signin", keys, map[string]string{"phone.key": "phone\n", "approval.key": "approvalsecret\n"})
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, notes)
	}
	if !strings.Contains(notes, "approval env: approvalsecret") {
		t.Errorf("the sign-in wasn't given the approval key:\n%s", notes)
	}
	if strings.Contains(notes, "args:") && strings.Contains(strings.Split(strings.Split(notes, "args:")[1], "\n")[0], "approvalsecret") {
		t.Error("the approval key is on the sign-in's command line")
	}
	for _, name := range []string{"TEST_E2E_KIFF_SESSION", "TEST_E2E_SETUP_KEY", "TEST_E2E_PHONE_KEY", "TEST_E2E_APPROVAL_KEY"} {
		if !strings.Contains(notes, "secret: "+name+" ") {
			t.Errorf("%s isn't set:\n%s", name, notes)
		}
	}
	for _, name := range []string{"phone.key", "approval.key"} {
		if _, err := os.Stat(filepath.Join(keys, name)); err == nil {
			t.Errorf("%s is left on disk after its secret is set", name)
		}
	}

	keys = t.TempDir()
	out, notes, err = runSignin(t, "signin", keys, map[string]string{"phone.key": "phone\n"})
	if err == nil || !strings.Contains(out, "no approval key") || strings.Contains(notes, "approval env") || strings.Contains(notes, "secret:") {
		t.Errorf("a sign-in with no approval key wasn't refused before it started (err %v):\n%s\n%s", err, out, notes)
	}
}

// A sign-in the person approved whose Setup claim fails keeps its session: the session, phone and approval secrets
// are set, Setup's isn't, and the session stays beside the phone key (0600) so setup-key claims it again with no one
// approving anything again, then removes both.
func TestAFailedClaimKeepsTheSessionForSetupKey(t *testing.T) {
	keys := t.TempDir()
	out, notes, err := runSignin(t, "signin", keys, map[string]string{"phone.key": "phone\n", "approval.key": "approval\n"}, "CLAIM=fails")
	if err == nil || !strings.Contains(out, "setup-key") {
		t.Fatalf("a failed claim didn't stop and say setup-key (err %v):\n%s", err, out)
	}
	for _, name := range []string{"TEST_E2E_KIFF_SESSION", "TEST_E2E_PHONE_KEY", "TEST_E2E_APPROVAL_KEY"} {
		if !strings.Contains(notes, "secret: "+name+" ") {
			t.Errorf("%s isn't set after the sign-in:\n%s", name, notes)
		}
	}
	if strings.Contains(notes, "secret: TEST_E2E_SETUP_KEY ") {
		t.Errorf("Setup's key was set with nothing claimed:\n%s", notes)
	}
	if b, err := os.ReadFile(filepath.Join(keys, "session")); err != nil || string(b) != "session" {
		t.Fatalf("the session isn't kept for setup-key: %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(keys, "session")); fi.Mode().Perm() != 0o600 {
		t.Errorf("the kept session is %v, not 0600", fi.Mode().Perm())
	}

	out, notes, err = runSignin(t, "setup-key", keys, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(notes, "setup-key with session session phone phone") || !strings.Contains(notes, "secret: TEST_E2E_SETUP_KEY ") {
		t.Errorf("setup-key didn't claim with the kept session and set the secret:\n%s", notes)
	}
	for _, name := range []string{"session", "phone.key"} {
		if _, err := os.Stat(filepath.Join(keys, name)); err == nil {
			t.Errorf("%s is left on disk after setup-key", name)
		}
	}
}

// An empty second line is Setup's key kept as it is: the sign-in sets no Setup secret.
func TestAnEmptySetupLineSetsNoSetupSecret(t *testing.T) {
	_, notes, err := runSignin(t, "signin", t.TempDir(), map[string]string{"phone.key": "phone\n", "approval.key": "approval\n"}, "CLAIM=kept")
	if err != nil || strings.Contains(notes, "secret: TEST_E2E_SETUP_KEY ") || !strings.Contains(notes, "secret: TEST_E2E_KIFF_SESSION ") {
		t.Errorf("err %v:\n%s", err, notes)
	}
}
