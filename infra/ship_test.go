package infra

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shipped runs ship.sh deploy <stack> with an aws that only writes down what it was asked.
func shipped(t *testing.T, stack string) (calls []string, ok bool) {
	t.Helper()
	// Read here too: go test keeps a result until a file that the test itself opened changes, and only bash opens these.
	for _, f := range []string{"ship.sh", "stack.sh"} {
		if _, err := os.ReadFile(f); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	aws := "#!/usr/bin/env bash\necho \"$*\" >> \"" + log + "\"\ncase \"$2\" in get-function-configuration) echo \"arn-of-$4\" ;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "aws"), []byte(aws), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "ship.sh", "deploy", stack)
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	b, _ := os.ReadFile(log)
	if err != nil {
		t.Logf("%s", out)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n"), err == nil
}

// The test server's deploy touches its own two functions alone. Each reads "changing" before its code does, and the commit after.
func TestTheTestServerSaysWhichCommitItRuns(t *testing.T) {
	head, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	calls, ok := shipped(t, "test")
	if !ok {
		t.Fatal("the deploy failed")
	}
	for _, fn := range []string{"agents-test", "agents-test-kiffalerts"} {
		before, code, label := -1, -1, -1
		for i, c := range calls {
			if c == "lambda tag-resource --resource arn-of-"+fn+" --tags commit=changing" {
				before = i
			}
			if strings.HasPrefix(c, "lambda update-function-code --function-name "+fn+" ") {
				code = i
			}
			if at := "lambda tag-resource --resource arn-of-" + fn + " --tags commit=" + strings.TrimSpace(string(head)); c == at || c == at+"-changed" {
				label = i
			}
		}
		if before < 0 || code < before || label < code {
			t.Errorf("%s: labelled as changing at call %d, its code at %d, its commit at %d", fn, before, code, label)
		}
	}
	for _, c := range calls {
		if strings.Contains(c, "--function-name ") && !strings.Contains(c, "--function-name agents-test") {
			t.Errorf("the test server's deploy touched another function: %s", c)
		}
	}
}

// Production's deploy updates its two functions' code and nothing else of them, and a stack nobody knows is refused before any call.
func TestProductionsDeployIsItsCodeAlone(t *testing.T) {
	calls, ok := shipped(t, "production")
	if !ok || len(calls) != 4 {
		t.Fatalf("ok %v, calls %q", ok, calls)
	}
	for i, want := range []string{"lambda update-function-code --function-name agents ", "lambda wait function-updated-v2 --function-name agents",
		"lambda update-function-code --function-name agents-kiffalerts ", "lambda wait function-updated-v2 --function-name agents-kiffalerts"} {
		if !strings.HasPrefix(calls[i], want) {
			t.Errorf("call %d is %q, want %q", i, calls[i], want)
		}
	}
	if calls, ok := shipped(t, "staging"); ok || calls[0] != "" {
		t.Errorf("an unknown stack: ok %v, calls %q", ok, calls)
	}
}

// The test server's version never changes under a sentence that runs there: its deploy waits in the sentences' own queue, and
// every workflow of that queue keeps the runs that wait, or a deploy would push a waiting sentence out.
func TestTheTestServersDeployWaitsWithTheSentences(t *testing.T) {
	files, err := filepath.Glob("../.github/workflows/*.yml")
	if err != nil {
		t.Fatal(err)
	}
	in := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		_, after, ok := strings.Cut(string(b), "group: test-account-2\n")
		if !ok {
			continue
		}
		in[filepath.Base(f)] = true
		block, _, _ := strings.Cut(after, "jobs:")
		block, _, _ = strings.Cut(block, "runs-on:")
		if !strings.Contains(block, "queue: max\n") {
			t.Errorf("%s doesn't keep the runs that wait", f)
		}
	}
	if !in["deploy.yml"] || !in["e2e-say.yml"] {
		t.Errorf("the deploy and the sentences aren't in one queue: %v", in)
	}
	b, err := os.ReadFile("../.github/workflows/deploy.yml")
	if err != nil {
		t.Fatal(err)
	}
	_, job, ok := strings.Cut(string(b), "\n  test-server:\n")
	job, _, _ = strings.Cut(job, "  deploy:\n")
	if !ok || !strings.Contains(job, "\n    environment: test\n") || !strings.Contains(job, "group: test-account-2\n") || !strings.Contains(job, "run: infra/ship.sh deploy test\n") || strings.Contains(job, "secrets.AWS_DEPLOY_ROLE") {
		t.Error("the test server's job isn't the test environment's own")
	}
}

// Only the test stack's deploy role may label a function.
func TestOnlyTheTestStacksDeployLabels(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	line := `if [ "$STACK" = test ]; then DEPLOY_MAY="$DEPLOY_MAY,\"lambda:TagResource\""; fi`
	if n := strings.Count(string(b), "lambda:TagResource"); n != 1 || !strings.Contains(string(b), line) {
		t.Errorf("aws.sh names lambda:TagResource %d times, or outside the test stack", n)
	}
}

// infra/aws.sh changes the test server's code too, and labels it the same way: "changing" before, its commit after.
func TestAwsShLabelsTheCodeItChanges(t *testing.T) {
	b, err := os.ReadFile("aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, up, ok := strings.Cut(string(b), "\nfunction_up() {")
	up, _, _ = strings.Cut(up, "\n}\n")
	changing, code, label := strings.Index(up, `label_commit "$STACK" "$1" changing`), strings.Index(up, "update-function-code"), strings.LastIndex(up, `label_commit "$STACK" "$1" "$(commit_here)"`)
	if !ok || changing < 0 || code < changing || label < strings.LastIndex(up, "function-updated-v2") || label < code {
		t.Errorf("function_up labels at %d and %d, and changes the code at %d", changing, label, code)
	}
	if n := strings.Count(string(b), "update-function-code"); n != 1 {
		t.Errorf("aws.sh changes code in %d places, and one is labelled", n)
	}
}
