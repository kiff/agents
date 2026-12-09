package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/kiff/agents/agent"
	"github.com/kiff/agents/session"
)

// planqueLines is what the transcript keeps of one of Setup's planque calls,
// or of planque's answer to one, so a read can say which answer showed Coach a
// name before it asked for it (Eval 48337502286: a held write asked for,
// whose name the transcript couldn't place, because it kept only calls
// carrying tools, cut at 240 characters, and only refusals).
//
//   - Every call, by its action, with its input on one line, and for a call
//     that names tools, the tools in full on a line of their own.
//   - describe's answer: the operations it listed, by name, and what it says
//     it held back. Never their arguments or titles.
//   - Every refusal, as before.
//
// actions keeps each call's action by its call, so its answer can be read as
// that action's.
func planqueLines(e session.Event, actions map[string]string) []string {
	switch e.Kind {
	case session.ToolCall:
		var b agent.ToolCallBody
		if json.Unmarshal(e.Body, &b) != nil || b.Tool != "planque" {
			return nil
		}
		var in struct {
			Action string          `json:"action"`
			Tools  json.RawMessage `json:"tools"`
		}
		_ = json.Unmarshal(b.Input, &in)
		actions[b.CallID] = in.Action
		action := in.Action
		if action == "" {
			action = "(no action)"
		}
		lines := []string{"setup → planque " + action + ": " + oneLine(string(b.Input))}
		if t := strings.TrimSpace(string(in.Tools)); t != "" && t != "null" {
			lines = append(lines, "setup → planque "+action+" tools: "+compactJSON(in.Tools))
		}
		return lines
	case session.ToolResult:
		var b agent.ToolResultBody
		if json.Unmarshal(e.Body, &b) != nil || b.Tool != "planque" {
			return nil
		}
		action := actions[b.CallID]
		if b.IsError {
			return []string{"planque refused " + cmp.Or(action, "a call") + ": " + oneLine(b.Text)}
		}
		if action != "describe" {
			return nil
		}
		var ans struct {
			Operations []struct {
				Name string `json:"name"`
			} `json:"operations"`
			Total   *int   `json:"total"`
			Matched *int   `json:"matched"`
			Held    string `json:"held"`
			More    string `json:"more"`
		}
		if json.Unmarshal([]byte(b.Text), &ans) != nil {
			return []string{"planque describe answered something that isn't its listing"}
		}
		names := make([]string, 0, len(ans.Operations))
		for _, o := range ans.Operations {
			names = append(names, o.Name)
		}
		line := "planque describe listed " + strconv.Itoa(len(names)) + ": " + strings.Join(names, ", ")
		if ans.Total != nil {
			line += "; total " + strconv.Itoa(*ans.Total)
		}
		if ans.Matched != nil {
			line += "; matched " + strconv.Itoa(*ans.Matched)
		}
		if ans.Held != "" {
			line += "; held: " + oneLine(ans.Held)
		}
		if ans.More != "" {
			line += "; " + oneLine(ans.More)
		}
		return []string{line}
	}
	return nil
}

// compactJSON is raw on one line, whole: a request's tools are what a read
// compares against what planque listed, so nothing of them is cut.
func compactJSON(raw json.RawMessage) string {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return strings.Join(strings.Fields(string(raw)), " ")
	}
	return b.String()
}
