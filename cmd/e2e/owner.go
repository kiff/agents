package main

import (
	"github.com/kiff/agents/cmd/internal/testaccount"
)

// The test account's client, phone, grants and sweep are shared with the
// Eval (cmd/internal/testaccount); these are their names here.
type (
	client = testaccount.Client
	phone  = testaccount.Phone
)
