package infra

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// stackSh runs a line of bash with infra/stack.sh sourced and returns its
// output and whether it succeeded.
func stackSh(t *testing.T, env []string, line string) (string, bool) {
	t.Helper()
	cmd := exec.Command("bash", "-c", ". ./stack.sh && "+line)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err == nil
}

// Production has one GitHub role, the deploy's, and it trusts the environment a person opens, and it alone: no other run,
// on main or on a branch, can take a role there.
func TestProductionSubjects(t *testing.T) {
	if got, ok := stackSh(t, nil, "github_subject production deploy"); !ok || got != "environment:production" {
		t.Errorf("production deploy: got %q (ok %v), want environment:production", got, ok)
	}
	for _, role := range []string{"eval", "eval-branches"} {
		if got, ok := stackSh(t, nil, "github_subject production "+role); ok {
			t.Errorf("production %s: got %q, want a refusal", role, got)
		}
	}
}

// The test stack's roles trust only the test environment, and it has no
// branch role at all.
func TestTestSubjectsAreTheTestEnvironmentOnly(t *testing.T) {
	for _, role := range []string{"deploy", "eval"} {
		got, ok := stackSh(t, nil, "github_subject test "+role)
		if !ok || got != "environment:test" {
			t.Errorf("test %s: got %q (ok %v), want environment:test", role, got, ok)
		}
	}
	if got, ok := stackSh(t, nil, "github_subject test eval-branches"); ok {
		t.Errorf("test eval-branches: got %q, want a refusal", got)
	}
}

// aws.sh takes every role's subject from github_subject, so the subjects above
// are the ones it writes, and no subject is left written by hand.
func TestAwsShTakesEverySubjectFromTheStack(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, role := range []string{"deploy", "eval"} {
		if !strings.Contains(s, `$SUB:$(github_subject "$STACK" `+role+`)`) {
			t.Errorf("aws.sh doesn't take the %s role's subject from github_subject", role)
		}
	}
	for _, v := range []string{`"$DEPLOY_SUB"`, `"$EVAL_SUB"`} {
		if !strings.Contains(s, `token.actions.githubusercontent.com:sub":`+v) {
			t.Errorf("aws.sh's trust doesn't use %s", v)
		}
	}
	if strings.Contains(s, `$SUB:ref:`) {
		t.Error("aws.sh still writes a subject by hand")
	}
	if !strings.Contains(s, `stack_check "$STACK" "$ACCOUNT"`) {
		t.Error("aws.sh doesn't run stack_check")
	}
}

func TestStackName(t *testing.T) {
	for env, want := range map[string]string{"": "production", "production": "production", "test": "test"} {
		got, ok := stackSh(t, []string{"AGENTS_STACK=" + env}, "stack_name")
		if !ok || got != want {
			t.Errorf("AGENTS_STACK=%q: got %q (ok %v), want %q", env, got, ok, want)
		}
	}
	if got, ok := stackSh(t, []string{"AGENTS_STACK=staging"}, "stack_name"); ok {
		t.Errorf("AGENTS_STACK=staging: got %q, want a refusal", got)
	}
}

// stack_check on the test stack refuses, before any change, every way a test
// run could reach production; production passes as before.
func TestStackCheck(t *testing.T) {
	const (
		acct  = "111111111111"
		pq    = "https://abc.lambda-url.eu-west-1.on.aws"
		att   = "kiff-agents-attachments-test"
		rep   = "kiff-agents-eval-reports-test"
		other = "222222222222"
	)
	// Production's account stands in as 222222222222 here: its hash replaces
	// the pinned one for these rows.
	call := func(stack, account, want, planques, notify, attachments, reports string) bool {
		q := func(v string) string { return "'" + v + "'" }
		_, ok := stackSh(t, nil, `PRODUCTION_ACCOUNT_SHA256=$(sha256_of `+other+`) && stack_check `+strings.Join([]string{q(stack), q(account), q(want), q(planques), q(notify), q(attachments), q(reports)}, " "))
		return ok
	}
	cases := []struct {
		name                             string
		stack, account, want, pq, notify string
		attachments, reports             string
		pass                             bool
	}{
		{"production as before", "production", acct, "", "https://planque.kiff.dev", "https://cloud.tafs.kiff.dev/v1/runs/ended", "kiff-agents-attachments", "kiff-agents-eval-reports", true},
		{"test, all its own", "test", acct, acct, pq, "", att, rep, true},
		{"test, its own notify URL", "test", acct, acct, pq, "https://xyz.lambda-url.eu-west-1.on.aws/v1/runs/ended", att, rep, true},
		{"test without the expected account", "test", acct, "", pq, "", att, rep, false},
		{"test in another account", "test", acct, other, pq, "", att, rep, false},
		{"test without a planque", "test", acct, acct, "", "", att, rep, false},
		{"test on production planque", "test", acct, acct, "https://planque.kiff.dev", "", att, rep, false},
		{"production planque, upper case, port, trailing dot", "test", acct, acct, "https://PLANQUE.kiff.dev.:443/", "", att, rep, false},
		{"production planque among two", "test", acct, acct, pq + ",https://planque.kiff.dev", "", att, rep, false},
		{"a subdomain of production planque", "test", acct, acct, "https://x.planque.kiff.dev", "", att, rep, false},
		{"production planque with userinfo", "test", acct, acct, "https://u@planque.kiff.dev", "", att, rep, false},
		{"production planque with a query", "test", acct, acct, "https://planque.kiff.dev?x=1", "", att, rep, false},
		{"production planque with a fragment", "test", acct, acct, "https://planque.kiff.dev#a", "", att, rep, false},
		{"production tafs cloud as a notify URL", "test", acct, acct, pq, "https://cloud.tafs.kiff.dev/v1/runs/ended", att, rep, false},
		{"production tafs cloud with a query", "test", acct, acct, pq, "https://cloud.tafs.kiff.dev?r=1", att, rep, false},
		{"test in production's account, named as expected", "test", other, other, pq, "", att, rep, false},
		{"any kiff.dev host", "test", acct, acct, "https://planque-test.kiff.dev", "", att, rep, false},
		{"kiff.dev itself as a notify URL", "test", acct, acct, pq, "https://kiff.dev/x", att, rep, false},
		{"an address by number", "test", acct, acct, "https://10.0.0.1", "", att, rep, false},
		{"an IPv6 address", "test", acct, acct, "https://[::1]/", "", att, rep, false},
		{"no host at all", "test", acct, acct, "https://", "", att, rep, false},
		{"an empty entry beside a good one", "test", acct, acct, pq + ",", "", att, rep, true},
		{"production's attachments bucket", "test", acct, acct, pq, "", "kiff-agents-attachments", rep, false},
		{"production's reports bucket", "test", acct, acct, pq, "", att, "kiff-agents-eval-reports", false},
		{"no attachments bucket", "test", acct, acct, pq, "", "", rep, false},
	}
	for _, c := range cases {
		if got := call(c.stack, c.account, c.want, c.pq, c.notify, c.attachments, c.reports); got != c.pass {
			t.Errorf("%s: passed %v, want %v", c.name, got, c.pass)
		}
	}
}

// Every name the stack makes ends with its suffix: none on production, -test
// on the test stack.
func TestStackSuffix(t *testing.T) {
	for stack, want := range map[string]string{"production": "", "test": "-test"} {
		got, ok := stackSh(t, nil, "stack_suffix "+stack)
		if !ok || got != want {
			t.Errorf("%s: got %q (ok %v), want %q", stack, got, ok, want)
		}
	}
	if _, ok := stackSh(t, nil, "stack_suffix staging"); ok {
		t.Error("stack_suffix staging: want a refusal")
	}
}

// aws.sh names nothing it makes without the suffix, so a test run never
// writes to a production name, in whichever account it runs.
func TestAwsShSuffixesEveryName(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"TABLE": "agents$S", "FN": "agents$S", "ALERTS_FN": "agents$S-kiffalerts",
		"ROLE": "agents$S-lambda", "ALERTS_ROLE": "agents$S-kiffalerts", "SCHED_ROLE": "agents$S-scheduler",
		"GROUP": "agents$S", "SWEEP": "agents$S-sweep",
		"SECRETS_PREFIX": "agents$S/", "ACCOUNTS_PREFIX": "agents$S-accounts/",
		"DRAFTS_PREFIX": "agents$S-drafts/", "SEALING_PREFIX": "agents$S-sealing/",
		"DRAFTS_KEY_ALIAS": "alias/agents$S-drafts", "KEYS_KEY_ALIAS": "alias/agents$S-keys",
		"MODEL_SECRET": "${AGENTS_MODEL_KEY_SECRET:-agents$S-model/anthropic}",
		"DEPLOY_ROLE":  "agents$S-github-deploy", "EVAL_ROLE": "agents$S-github-eval",
	}
	lines := strings.Split(string(b), "\n")
	for name, value := range want {
		found := false
		for _, l := range lines {
			if strings.TrimSpace(l) == name+"="+value {
				found = true
			}
			if strings.HasPrefix(strings.TrimSpace(l), name+"=agents-") || strings.HasPrefix(strings.TrimSpace(l), name+"=alias/agents-") {
				t.Errorf("aws.sh sets %s without the suffix: %q", name, l)
			}
		}
		if !found {
			t.Errorf("aws.sh doesn't set %s=%s", name, value)
		}
	}
	// The stack is known before the first name, so the suffix is set when it's used.
	s := string(b)
	if i, j := strings.Index(s, `S=$(stack_suffix "$STACK")`), strings.Index(s, "TABLE=agents$S"); i < 0 || j < 0 || i > j {
		t.Error("aws.sh sets the names before the stack's suffix")
	}
}

// The test environment admits main alone.
func TestEnvMainOnly(t *testing.T) {
	cases := []struct {
		protection, policies string
		pass                 bool
	}{
		{"[false,true]", "branch:main", true},
		{"[false,true]", "branch:main,branch:dev", false},
		{"[false,true]", "branch:*", false},
		{"[false,true]", "tag:main", false},
		{"[false,true]", "", false},
		{"[true,false]", "", false},
		{"null", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		_, ok := stackSh(t, nil, "env_main_only '"+c.protection+"' '"+c.policies+"'")
		if ok != c.pass {
			t.Errorf("env_main_only %q %q: passed %v, want %v", c.protection, c.policies, ok, c.pass)
		}
	}
}

// The pinned hash is a SHA-256 (64 hex digits), and sha256_of gives the same
// digits as Go does.
func TestProductionAccountPin(t *testing.T) {
	got, ok := stackSh(t, nil, `printf '%s' "$PRODUCTION_ACCOUNT_SHA256"`)
	if !ok || len(got) != 64 || strings.Trim(got, "0123456789abcdef") != "" {
		t.Fatalf("PRODUCTION_ACCOUNT_SHA256 isn't 64 hex digits: %q", got)
	}
	h, ok := stackSh(t, nil, "sha256_of 111111111111")
	sum := sha256.Sum256([]byte("111111111111"))
	if !ok || h != hex.EncodeToString(sum[:]) {
		t.Errorf("sha256_of: got %q, want %x", h, sum)
	}
}

// The reports' bucket and its role are the test stack's alone, and that role may list its own agents function's tags (its
// commit tag) and nothing else of Lambda.
func TestTheReportsRoleIsTheTestStacksAlone(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "if [ \"$STACK\" = test ]; then\nEVAL_ROLE=")
	section, rest, closed := strings.Cut(section, "\nfi\n\n")
	if !ok || !closed {
		t.Fatal("aws.sh doesn't keep the reports' role inside the test stack's own section")
	}
	for _, s := range []string{`role "$EVAL_ROLE"`, `--role-name "$EVAL_ROLE"`, `create-bucket --bucket "$REPORTS"`} {
		if !strings.Contains(section, s) || strings.Contains(rest, s) {
			t.Errorf("aws.sh does %s outside the test stack's section", s)
		}
	}
	if n := strings.Count(section, `"Action":"lambda:`); n != 1 || !strings.Contains(section, `"Action":"lambda:ListTags","Resource":"'"$ARN_FN"'"`) {
		t.Errorf("the reports' role may do more of Lambda than list its own function's tags (%d Lambda actions)", n)
	}
}

// The reports' role sends a plan's seed mails by SES alone, from the one writer's identity as its one address, to the kept
// mailbox alone, all three read at the apply and none written here, and never where no recipient is named at all (a
// ForAllValues condition holds over none); without them the statement is taken away. An address
// that isn't one plain address stops the apply.
func TestTheReportsRoleSendsTheSeedsMailsToTheKeptMailboxAlone(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(b), "if [ \"$STACK\" = test ]; then\nEVAL_ROLE=")
	section, rest, _ := strings.Cut(section, "\nfi\n\n")
	statement := `{"Effect":"Allow","Action":"ses:SendEmail","Resource":"'"$SEED_IDENTITY"'","Condition":{"StringEquals":{"ses:FromAddress":"'"$SEED_FROM"'"},"ForAllValues:StringEquals":{"ses:Recipients":["'"$SEED_TO"'"]},"Null":{"ses:Recipients":"false"}}}`
	if strings.Count(section, `"Action":"ses:`) != 1 || !strings.Contains(section, statement) || strings.Contains(rest, "ses:") {
		t.Error("the reports' role may send otherwise than from the writer to the kept mailbox alone, or outside the test stack's section")
	}
	if !strings.Contains(section, "delete-role-policy --role-name \"$EVAL_ROLE\" --policy-name eval-seed-mail") {
		t.Error("with no writer and mailbox set, the statement isn't taken away")
	}
	for _, line := range strings.Split(section, "\n") {
		if strings.Contains(line, "@") && !strings.Contains(line, "plain_address()") && !strings.Contains(line, "A-Za-z0-9._@+-") {
			t.Errorf("an address written in aws.sh: %s", strings.TrimSpace(line))
		}
	}
	fn := regexp.MustCompile(`(?m)^plain_address\(\) .*$`).FindString(section)
	for addr, ok := range map[string]bool{"writer@test.invalid": true, "a.b+c@mail.example.com": true, "": false, "two@a.com,three@b.com": false,
		`x"@a.com`: false, "x@a.com ": false, "x@localhost": false} {
		err := exec.Command("bash", "-c", fn+`; plain_address "$0"`, addr).Run()
		if (err == nil) != ok {
			t.Errorf("plain_address %q: %v", addr, err)
		}
	}
}

// Production's deploy waits for its environment's reviewer, and its role trusts that environment alone: the workflow and
// the trust say the same, or a merge would either deploy by itself or never.
func TestProductionDeploysBehindItsEnvironment(t *testing.T) {
	b, err := os.ReadFile("../.github/workflows/deploy.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, job, ok := strings.Cut(string(b), "\n  deploy:\n")
	got, trusted := stackSh(t, nil, "github_subject production deploy")
	if !ok || !trusted || !strings.Contains(job, "\n    "+strings.Replace(got, ":", ": ", 1)+"\n") {
		t.Fatalf("the deploy job doesn't run in %q", got)
	}
}
