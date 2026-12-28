package planque

import (
	"encoding/json"
	"slices"
)

// What Coach is told of one kind of situation is told by the answer that opens it, and read by nobody else's job. The tool's
// description holds what every connection needs.

// Choosing comes with a vendor's tools, where the taf's are picked from them: catalog's lists, a search's, and a key vendor's operations.
const Choosing = "Ask for the tools the job uses. Copy each argument's name, path and id from what you read here or in catalog {grant, tool}, never from memory: a limit on a wrong path holds nothing. " +
	"A limit on what a write touches or who it reaches (one sheet, one folder, one address) goes in fixed_arguments, on a path you read; one you can't fix is said in the rules notice as \"in its instructions\", never as kept by the connection or the Card. " +
	"Where the owner said who alone gets a message, fix it to an address they typed or picked in this chat, with every other field that could add somebody (a copy, a hidden copy, a group) empty or left out; an owner who didn't say that isn't asked. " +
	"A tool that takes an operation's name and its parameters is narrowed to one operation: read that operation's fields first with the vendor's describing tool, as a setup read. They sit at parameters.<field>, each named as that read lists it."

// ChoosingRunsWith is added where a listed tool has runs_with.
const ChoosingRunsWith = " A tool with runs_with asks the owner on every call that sends any other argument (a folder others share, a guest). Where the job never needs one, name only those it uses as its arguments: it then runs by itself. Where it does, leave it open and tell the owner that such a call asks them."

// ChoosingProfile is added where the tools are a managed app's: KIFF reads what each does from the profile sent with them.
const ChoosingProfile = "These go with a profile, in the shape of this answer's profile, one operation for each tool: tools {grant, tools, profile}. The owner reads and approves it, so say each tool's effect as it is. " +
	"A send, or a draft email or reply, also carries resource {arg, noun, outside: true}, arg being its thread or recipient argument: it can reach people outside the owner's company once sent. " +
	"A draft that stays inside, never a message, carries resource {arg, noun, outside: false}, arg being the record's: a draft that doesn't say is counted as reaching outside."

// profileShape is that profile, with what each field holds in its place.
var profileShape = json.RawMessage(`{"v":"kiff.profile.v1","vendor":"the app's title","transport":"rest","pin":{"kind":"none"},"source":"drafted","test_proven":false,` +
	`"operations":[{"tool":"the name you give it","title":"what it does, a few words","kind":"read, or write",` +
	`"effect":"a write only: sends (a message or email leaves), writes (it changes a record), none_until_approved (a draft), records_money or moves_money (these two also need amount)","shape":"single"}]}`)

// PickingAnEvent comes with an app's events.
const PickingAnEvent = "Pick an event as you pick an action, and draft it into the taf's dial: the owner approves its exact filters."

// OnDemand comes with a connection whose app no operator reviewed.
const OnDemand = "This app was set up on the owner's pick, and no operator reviewed it: draft every tool of it that changes data or moves money to ask the owner each time (0 a day, held), reads open, and say so in the rules."

// OnDemandInAList says which of a taf's connections OnDemand is about.
const OnDemandInAList = "Of a connection with on_demand: " + OnDemand

// choosing is what's told with these tools, by what they are, and the shape of the profile they go with, where they go with one.
func choosing(tools []catalogTool) (said string, profile json.RawMessage) {
	if len(tools) == 0 {
		return "", nil
	}
	said = Choosing
	if slices.ContainsFunc(tools, func(t catalogTool) bool { return len(t.RunsWith) > 0 }) {
		said += ChoosingRunsWith
	}
	more, profile := withProfile(tools)
	if more != "" {
		said += " " + more
	}
	return said, profile
}

// withProfile is what's told of the profile that these tools go with, and its shape, where they go with one.
func withProfile(tools []catalogTool) (said string, profile json.RawMessage) {
	if !slices.ContainsFunc(tools, func(t catalogTool) bool { return t.Slug != "" }) {
		return "", nil
	}
	return ChoosingProfile, profileShape
}

// beside is planque's answer with one more field, or as it came where it isn't an object or has the field already.
func beside(raw []byte, field, said string) string {
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil || out == nil || out[field] != nil {
		return string(raw)
	}
	out[field], _ = json.Marshal(said)
	b, _ := json.Marshal(out)
	return string(b)
}
