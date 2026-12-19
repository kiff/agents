// Command stackcheck is cmd/internal/stack's check on its own, for eval.yml's
// first steps, which read hosts before any binary of the run starts: it exits
// 1, naming the setting, when the stack the run names isn't the one its hosts
// are on, and 0 otherwise. It prints no value.
package main

import (
	"fmt"
	"os"

	"github.com/kiff/agents/cmd/internal/stack"
)

func main() {
	if err := stack.Check(os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
