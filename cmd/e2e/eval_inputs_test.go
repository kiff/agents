package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// No step of the Eval writes an expression into its script: a dispatch's input (repeat, suites, a label) is only ever
// read from the env, as an argument, so it can't become shell beside the e2e secrets. The run's repeat is the job's
// REPEAT, which every suite's command reads as "$REPEAT".
func TestTheEvalsScriptsHoldNoExpressions(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "eval.yml"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	scripts := 0
	for i := 0; i < len(lines); i++ {
		rest, ok := strings.CutPrefix(lines[i], "        run: ")
		if !ok {
			continue
		}
		scripts++
		script := []string{rest}
		if rest == "|" || rest == ">" || strings.HasPrefix(rest, "|") || strings.HasPrefix(rest, ">") {
			script = script[:0]
			for i+1 < len(lines) && (strings.HasPrefix(lines[i+1], "          ") || strings.TrimSpace(lines[i+1]) == "") {
				i++
				script = append(script, lines[i])
			}
		}
		for _, l := range script {
			if strings.Contains(l, "${{") {
				t.Errorf("eval.yml line %d: an expression in a script, %q: read it from the step's env", i+1, strings.TrimSpace(l))
			}
		}
	}
	if scripts < 10 {
		t.Fatalf("read only %d scripts from eval.yml: its shape changed, and this test reads nothing", scripts)
	}
	if n := strings.Count(string(b), "\n      REPEAT: ${{ inputs.repeat || '1' }}\n"); n != 1 {
		t.Errorf("the job's REPEAT is set %d times, want once: every suite's command reads it", n)
	}
}
