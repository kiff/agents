// Package planque is the tool through which an agent asks planque
// (kiff/planque) for access to a vendor account, and follows the request:
// planque keeps the vendor's sign-in, and the owner approves on their phone
// (kiff/agents#91, contract 2 on kiff/planque#1).
//
// Asking grants nothing: a grant is pending until the owner's phone signs
// it, and connected only after the owner signs in at the vendor and the
// phone confirms. So the tool is an Own tool, like memory. It calls planque
// with the agent's own KIFF key, which planque checks with KIFF; it never
// sees a vendor token.
package planque

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/agents/model"
	"github.com/kiff/agents/run"
	"github.com/kiff/agents/tool"
)

// Name is the tool's name, as the model sees it.
const Name = "planque"

// Tool is one agent's planque.
type Tool struct {
	base, tenant, key string
	http              *http.Client
	// reads calls a setup_reads tool through KIFF's gateway, with the
	// agent's own key (kiff/tafs#138, gate A). Nil: no read is made.
	reads Reader
}

// Reader calls one of the account's tools through KIFF's gateway, as the
// agent: KIFF decides it on the agent's Card, issues the permit planque
// sends it with, and keeps its receipt and its line in the Record.
type Reader interface {
	Call(ctx context.Context, name string, input json.RawMessage) (tool.Result, error)
}

// ReadThrough has the agent's reads (setup_reads) go through KIFF's gateway
// at r, and returns t.
func (t *Tool) ReadThrough(r Reader) *Tool {
	t.reads = r
	return t
}

// New returns the planque tool for the agent whose KIFF key is key, on the
// planque at base (for example https://planque.kiff.dev).
func New(base, tenant, key string, hc *http.Client) *Tool {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Tool{base: strings.TrimRight(base, "/"), tenant: tenant, key: key, http: hc}
}

func (t *Tool) Access() tool.Access { return tool.Own }
func (t *Tool) Gateway() bool       { return false }

// Reads reports whether a call only reads: status, catalog, read, grants,
// search, events and guide ask planque what is there; request and tools ask
// for something.
func (t *Tool) Reads(input json.RawMessage) bool {
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(input, &in)
	return in.Action == "status" || in.Action == "catalog" || in.Action == "read" || in.Action == "grants" || in.Action == "search" || in.Action == "events" || in.Action == "guide"
}

func (t *Tool) Spec() model.ToolSpec {
	return model.ToolSpec{
		Name: Name,
		Description: "Ask planque for access to a vendor account for a taf, and follow the request. planque keeps the vendor's sign-in; you never see a token. " +
			"A taf with no app needs no connection: never request one for it; draft it with kiff_draft submit {agent_id, label, no_tools: true, cards: []}. " +
			"To look before you choose: request {server, agent} with no tools connects first. Once the owner signed in, the grant is listed, " +
			"and catalog {grant} shows the vendor's tools (name, description, arguments, read_only) and the account the sign-in acts in; nothing is called. " +
			"The catalog follows vendor pages and lists tools by name. If next_cursor is present, catalog {grant, cursor: next_cursor} continues the list; keep going to find tools on later pages. In a large catalog some tools are shortened (shortened: true: arguments or description left out); catalog {grant, tool} searches the pages for one in full, so ask for the ones you need. " +
			"A long catalog is never a reason to stop: catalog {grant, q} searches it by words (name and description, every word must match) across its pages and answers the matches in full, so ask with words from the job (\"find page\", \"list invoices\") and pick from them. " +
			"Then tools {grant, tools} sets the taf's tools from that catalog, and the owner is shown nothing for them yet: the taf's draft comes next, and its one approval connects every app of the job. " +
			"On a connected grant, tools {grant, tools} adds the tools sent (only those to add) to what it has: the owner approves the addition once, " +
			"with no sign-in, and its tools keep working meanwhile. So a taf has one connection per vendor: grants {agent} lists the connections you asked for a taf's agent " +
			"(id, agent, vendor, server, status, created, kind, tools); add to the one for that vendor rather than requesting another. " +
			"grants with no agent lists every connection asked for on the account, each with its agent, and says when it was another chat that asked: when you no longer have the agent id " +
			"or grant id of a taf you set up in this chat, find it there, never ask for a new connection or the owner to sign in again. " +
			"Each grant's kind is how it reaches its vendor: vendor_sign_in (the vendor's own server, signed in on the vendor's page: request {server} asks for the same), " +
			"provider (a provider's app: request {entry} with its entry; its mode and mode_words say live, test, or not known yet, treated as live), " +
			"key (a REST key: request {api} with its api) or browser. Before proposing an app for a vendor the account already connects, " +
			"read grants with no agent: the same kind is the one to offer first. " +
			"request {server, agent, tools} asks for known tools at once, with an approval of its own: an app of a new taf is connected first, with no tools. server is the vendor's MCP server URL. " +
			"A vendor with a REST API and no MCP server is reached by its key instead: request {api: {url, base, auth: {in, name}}, agent, tools}, " +
			"where url is the vendor's published OpenAPI description (JSON), base the URL its operations' paths start from, and auth where the key goes " +
			"(in: header or query, name: the header or parameter the vendor's docs name). The owner gives the key on their phone, with the approval, straight to planque; never ask for it. " +
			"name marks a new taf's KIFF agent (e.g. support): the tool makes the agent's id from taf_name, never from name, with a random part so it is new, " +
			"and the answer's agent is that id, to use from then on (its draft, its result); agent, instead of name, is an id already made, sent as given. " +
			"With either, taf_name is the taf's name as the owner will read it (e.g. Overdue invoice reminders): the approval names the taf by it, never by its agent id. " +
			"When the account already has a connected grant to the vendor (grants with no agent lists them), request {reuse: <its id>, name or agent, taf_name, tools} instead: the new taf's grant uses that sign-in or key; " +
			"a provider's app (entry) is reused with tools: [] and nothing more (no entry, uses or setup_reads), its tools picked after from catalog {grant}; " +
			"A taf that works on websites: request {entry: \"browser@1\", name or agent, taf_name, browser: {sites, acts?, currency?, driver?, chrome_name?}, tools}, where sites are only the hosts the owner named (when the Chrome line says the Card limits it: only the hosts the job writes on, none if it only reads, with acts giving each its kinds, sign_in, submit or upload; never a scope), currency only with browse_pay, driver \"extension\" for the owner's own Chrome (none for planque's hosted browser, which runs it whenever it's offered), and chrome_name, with that driver, the paired Chrome the owner chose, as its name is listed, when more than one is paired; the answer's way (chrome, with its chrome_name, or hosted) is where planque made it run: tell the owner that way, never the one you meant to ask for, and tools are planque's browse_open, browse_read, browse_act, browse_checkout and browse_pay, each {tool, title}; " +
			"in the owner's own Chrome, browse_hand and browse_hand_result too, only when a step is the person's to do in the page (a card number, a check, a click the taf mustn't make): the taf hands it over and reads their answer, never doing that step itself. " +
			"ask for a new sign-in or key only when there's none, planque refuses the reuse, or the owner wants another account at the app: request {…, new_sign_in: true}. Without it planque uses the one the owner has, or answers with what they have connected and how to ask on it. Each tool is {tool, name?, title, read_only?, setup_reads?, amount_argument?, amount_unit?, amount_scale?, resource_argument?, unit_lookup?, fixed_arguments?, arguments?}: " +
			"title says what the tool does, in the owner's words and language, on one line (e.g. Reply to a ticket, Read an event): the owner's approval, KIFF's Card and the record name the tool by it, never by its name. " +
			"fixed_arguments pins a vendor argument (by dotted path) to a value; arguments are then the only ones the taf may give, each {path, type, required?}. required says that no call goes without it: set it where the app requires the field, and where leaving it out does more than the job asks (how much, to whom, which one). A field of words that the app lets a call leave out stays so. " +
			"A catalog tool with runs_with asks the owner on every call that sends any other argument (a folder others share, a guest). Where the job never needs one, ask for the tool with those of runs_with it uses as its arguments: it then runs by itself, and its Card says just that. Where the job does need one, leave it open and tell the owner that such a call asks them. " +
			"Every argument's path is a field the vendor's operation takes, read from the vendor's own description of it (its OpenAPI description, or the vendor tool that describes an operation's fields), never made up: " +
			"to narrow a broad tool (one that takes an operation's name and its parameters) to one operation, connect the describing tool first, with setup_reads, and add the write after the owner approved it. " +
			"amount_argument names only the argument the operation takes for the money it moves, in its own units; a write that moves no money (posting a reply, moving a meeting, sharing a file) has none, and its Card limits its calls. " +
			"resource_argument names the string argument the call acts on, one the taf's read of it takes, by its exact name in the tool's own input schema (catalog lists it) or the operation's fields: " +
			"copy that name, never the thing's (a sheet, a ticket, a payment) when the argument is called otherwise; planque refuses any name the tool doesn't take. " +
			"So with amount_argument, unit_lookup's argument and every fixed_arguments and arguments path: each is copied from what you read, never named from memory. " +
			"Read before you fix: before a fixed_arguments or arguments path goes in a request, read that operation's fields (catalog {grant, tool} in full, or the vendor's describing tool); never leave out a limit the owner agreed because you didn't read them. " +
			"Where the owner said who alone gets a message, themselves or somebody else, fix that recipient at an address they typed or picked in this chat, and every other field that could add one (a copy, a hidden copy, a group) empty, or leave it out of arguments: " +
			"nothing then goes to anybody else, and the approval says so where it can. An owner who didn't say that isn't asked about it. " +
			"To \"me\" is an address too, and a grant's account_name isn't one: it says how they sign in, and their mail may arrive elsewhere. Its mailbox is one that theirs is known to receive on: fix that one and ask nothing. " +
			"With none, and no address in what they wrote, ask it once among the job's other questions, \"Which address should it go to?\", with an account_name that's an address written out as one of the choices, and as that option's description, in their language: " +
			"\"tafs can't tell whether mail sent to this address reaches you. Pick it only if your mail arrives there.\" So for an address you write into the taf's instructions. " +
			"Once they said which is theirs, send it as theirs with the tools: it's kept with this sign-in from their approval on. Told that it isn't theirs any more, forget {grant}; what they approved before stays as it is. " +
			"A limit on what a write touches or who it reaches (one sheet, one column, one folder, one address) is fixed only on a path you read; one you can't fix is said in the rules notice as \"in its instructions\", never as kept by the connection or the Card. " +
			"unit_lookup {tool, argument, path} names, for a tool that moves money, the read that says its unit: " +
			"the read's name (not its vendor tool), its argument that takes the same id, and where the unit is in its answer; KIFF refuses a call in another unit than the Card's. " +
			"A tool that moves money always names its unit_lookup: planque refuses it without one. " +
			"An operation reached through a vendor's API tool takes its fields at parameters.<field>, each named as that API's details read lists it (an id, not the path's own word for it). " +
			"When the vendor has both test and live, the grant says which the sign-in acts in; set up in test first when the owner has it. " +
			`e.g. {"tool":"post_reply","title":"Reply to a ticket","resource_argument":"ticket","fixed_arguments":{"workspace":"w_1"},` +
			`"arguments":{"ticket":{"path":"ticket","type":"string","required":true},"body":{"path":"body","type":"string","required":true}}} ` +
			"pins the workspace and makes the ticket and the reply required, so no reply leaves them out or goes elsewhere. " +
			"Each answer is the grant's id, status and the text the owner will read (each tool by its title; its exact terms are under Details). Asking grants nothing. An answer with next says what follows it. A pending one with none waits for the owner's approval: show it with the grant id. " +
			"setup_reads: true, on a read-only tool, lets you read it yourself once the owner approved it: read {grant, tool, arguments}, with the name the grant lists. " +
			"A setup read KIFF refuses as closed on your reader Card opens only on the owner's approval, here: tell them what you couldn't look at, and only if they say yes, reads_again {grant, setup_reads} asks for it on the connected grant (nothing else changes), then show {type: \"approval\", grant}. " +
			"A first request that connects first takes your setup reads: request {entry, setup_reads} or {server, tools: [], setup_reads}, by the vendor's tool names, approved with the sign-in and connected once signed in (checked against what it lists), so no second approval; with tools at once, a key or reuse, they go on the tools. " +
			"Tools set while they wait for the owner come back declared: true, in KIFF but unusable until approved: draft the taf's Card over them then, and one approval signs both. Their no on that card ends what it asked for as well: status says what's left. withdraw {grant} ends a request they turned down in words, with no card answered. " +
			"Use it for a vendor's tool that lists an operation's fields, so you name each argument's path from the vendor, never by guess. " +
			// A person knows a name and the app wants an id: an event that takes one exact address ended a set-up at "I need
			// their address", which was only in the mail Coach could have asked to look at.
			"Use it too when an argument or an event's filter wants an id or an address and the owner gave a name: never send them to find it. " +
			"Say what you'd look at and what for, and ask for that read; on their yes read only that, show them what it found, every match when there's more than one, and set the one they choose. " +
			"When it finds none, or they'd rather not, ask them for it, or offer another filter the event takes. " +
			// Coach sets a taf up, and the taf does the work.
			"A setup read finds what a taf needs to be set up, and never does the owner's job: asked for the work itself, you give it to the taf that does it, or offer to set one up. " +
			"status {grant}: pending, approved, signed_in, listed (signed in, tools listed, none given yet), connected (the tools are in KIFF), " +
			"failed (with a reason) or disconnected. Only connected means the taf can use the tools; the owner's word in the chat is not enough. " +
			"Before connecting anything, when the owner names no app: search {q} finds tools across every app the catalog can connect, by a few words from the job " +
			"(\"overdue invoice\", \"send reminder email\"; two or three short searches beat one long one), each tool with its app (entry, app_title) and the app's state: " +
			"available, or needs_setup (not connectable until an operator sets it up: say so, and offer another app). q says the job. An app the owner didn't name, and hasn't connected, is left out of it: which one they use is theirs to say. apps narrows a search to the apps named (their app slugs). " +
			"Propose the apps to the owner, then connect each chosen one with request {entry} (the entry search gave, such as connector:composio:gmail, never a URL) and name or agent, with no tools, " +
			"and uses: the slugs of the tools search found that the taf will use, so the app's sign-in asks only for what they need (else the owner reads that it asks for more than the taf uses); " +
			"once the owner signed in, pick its tools with catalog {grant} and ask for them with tools {grant, tools, profile}. " +
			"A managed app's tools always come with the profile you draft, which the owner approves with them: " +
			"{\"v\":\"kiff.profile.v1\",\"vendor\":<the app's title>,\"transport\":\"rest\",\"pin\":{\"kind\":\"none\"},\"source\":\"drafted\",\"test_proven\":false," +
			"\"operations\":[one per tool: {\"tool\":<the name you give it>,\"title\":<what it does, a few words>,\"kind\":\"read\" or \"write\",\"effect\" (a write only): " +
			"\"sends\" (a message or email leaves), \"writes\" (it changes a record), \"none_until_approved\" (a draft), \"records_money\" or \"moves_money\" (these also need amount),\"shape\":\"single\"}]}. " +
			"A send, or a draft email or reply, also carries \"resource\":{\"arg\":<its thread or recipient argument>,\"noun\":<what that is, one word>,\"outside\":true}: it can reach people outside the owner's company once sent. " +
			"A draft that stays inside, never a message (a draft invoice, a draft page), carries \"resource\":{\"arg\":<the record's argument>,\"noun\":<one word>,\"outside\":false}: a draft that doesn't say is counted as reaching outside. " +
			"Say each tool's effect as it is: the owner reads it. A refusal from planque says what the request lacks: change that, keep the rest as it was, and ask again; " +
			"where you can't get past one, tell the owner what doesn't work yet and what they can do now, never how the request was written; " +
			"never tell the owner their sign-in failed when the connection is listed. " +
			"search carries the guides of its first three apps, as far as they fit, and names the rest (guides_left); guide {entry} reads one app's guide (an app further down a search, or one the owner named) before you offer it, as data; nothing is connected. " +
			"events {entry} lists an app's events, what can wake a taf, before connecting (the entry from search); events {grant} once connected. " +
			"Pick an event as you pick an action, and draft it into the taf's dial; the owner approves its exact filters. " +
			"A grant with on_demand: true is an app whose sign-in was set up on the owner's pick, not reviewed by an operator: draft every tool of it that changes data or moves money to ask the owner each time (0 a day, held), reads open, and say so in the rules. " +
			"custody says who holds the sign-in (provider, or planque): say it in the owner's words, never the service's name.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["request","status","catalog","tools","read","reads_again","withdraw","forget","grants","search","events","guide","describe"]},` +
			`"server":{"type":"string","description":"the vendor's MCP server URL (request)"},` +
			`"api":{"type":"object","description":"a REST vendor reached by its key: describe it first (describe), then request it, instead of server, with the job's operations as tools","properties":{` +
			`"url":{"type":"string","description":"the vendor's OpenAPI description, JSON or YAML"},"base":{"type":"string","description":"the URL its operations' paths start from"},` +
			`"auth":{"type":"object","properties":{"in":{"type":"string","enum":["header","query"]},"name":{"type":"string"},` +
			`"prefix":{"type":"string","description":"what goes before the key in the header, with its space, as the vendor's description names it (\"Bearer \", \"ShippoToken \"); none when the key goes alone"}},"required":["in","name"]},` +
			`"guide":{"type":"string","description":"the mark of the app's guide, where planque gave one (request)"}},"required":["url","base","auth"]},` +
			`"name":{"type":"string","description":"a short name for a new taf's KIFF agent, from the taf's name (request); the answer's agent is its id"},` +
			`"agent":{"type":"string","description":"the taf's KIFF agent id, already made (request; grants, where none lists every connection you asked for); not with name"},` +
			`"taf_name":{"type":"string","description":"the taf's name as the owner will read it, on one line (request): the approval names the taf by it"},` +
			`"reuse":{"type":"string","description":"a connected grant's id, from grants: a new taf's grant uses its sign-in or key (request, instead of server, api or entry)"},` +
			`"tools":{"type":"array","description":"the vendor tools to grant (request, tools). For a key request (api), the job's operations by the names describe gives, never none, so the key and the Card are one approval; none only to connect a sign-in first. Each with its full spec, as on a connected grant; before a key, from describe's arguments","items":{"type":"object","properties":{` +
			`"tool":{"type":"string"},"title":{"type":"string","minLength":1},"name":{"type":"string","description":"its own name, one per operation"},` +
			`"read_only":{"type":"boolean"},"setup_reads":{"type":"boolean"},` +
			`"fixed_arguments":{"type":"object","description":"pins: path → value, never changed by the taf (the account, the mode, the operation); a tool with pins names in arguments what the taf sets"},` +
			`"arguments":{"type":"object","description":"what the taf sets: name → {path, type, required}, each one of the operation's arguments; none leaves them all open, and isn't allowed with pins"},` +
			`"resource_argument":{"type":"string","description":"what a write acts on: one of its string arguments, required"},"resource_path":{"type":"string"},` +
			`"amount_argument":{"type":"string","description":"the argument that moves money: one of its integer arguments (string for a decimal amount)"},` +
			`"amount_path":{"type":"string"},"amount_format":{"type":"string"},"amount_unit":{"type":"string"},"amount_scale":{"type":"integer"},` +
			`"unit_lookup":{"type":"object","description":"the read that says a call's unit","properties":{"tool":{"type":"string"},"argument":{"type":"string"},"path":{"type":"string"}}},` +
			`"amount_lookup":{"type":"object","description":"the read that says a call's amount from its resource","properties":{"tool":{"type":"string"},"argument":{"type":"string"},"path":{"type":"string"}}}},` +
			`"required":["tool","title"]}},` +
			`"grant":{"type":"string","description":"the grant's id (status, catalog, tools)"},` +
			`"tool":{"type":"string","description":"one tool of the catalog, to read it in full (catalog); a setup_reads tool, by the name the grant lists (read)"},` +
			`"cursor":{"type":"string","description":"the previous answer's next_cursor, to continue listing or searching (catalog, search, events)"},` +
			`"q":{"type":"string","description":"a few words to find tools by, in English whatever language the owner writes in (the apps name their tools in English): across apps before connecting (search), in a connected grant's catalog (catalog), or in a key vendor's API before requesting it (describe): a big API answers its count until you give words from the job"},` +
			`"apps":{"type":"array","description":"the apps to search in, by their app slugs; none searches every app (search)","items":{"type":"string"}},` +
			`"entry":{"type":"string","description":"a catalog entry from search, such as connector:composio:gmail: the app to connect (request, instead of server or api), or whose events to list before connecting (events; or grant, once connected), or whose guide to read (guide)"},` +
			`"uses":{"type":"array","items":{"type":"string"},"maxItems":20,"description":"with request {entry}: the slugs of the app's tools the taf will use, as search named them: the sign-in asks only for what they need"},` +
			`"browser":{"type":"object","description":"with request {entry: browser@1}: the sites the taf's browser may open, only the hosts the owner named, the one currency browse_pay pays in, driver extension for the owner's own Chrome (omit it for planque's hosted browser), and with it chrome_name, the paired Chrome the owner chose, as its name is listed, when more than one is paired","properties":{"sites":{"type":"array","items":{"type":"string"},"maxItems":20},"acts":{"type":"object","additionalProperties":{"type":"array","items":{"type":"string","enum":["sign_in","submit","upload"]},"uniqueItems":true}},"currency":{"type":"string"},"driver":{"type":"string","enum":["extension"]},"chrome_name":{"type":"string","maxLength":64}}},` +
			`"new_sign_in":{"type":"boolean","description":"with request {entry}, {server} or {api}: a sign-in or key of its own, although the owner has the app connected: only where they want another account at the app, or what's connected can't do the job; without it, what's connected is used, or planque answers with it"},` +
			`"setup_reads":{"type":"array","items":{"type":"string"},"maxItems":10,"description":"with a first request that connects first, {entry} or {server} with tools []: your own setup reads, by the vendor's tool names; the owner approves them with the sign-in. With reads_again {grant}: the closed reads the owner said yes to"},` +
			`"arguments":{"type":"object","description":"the read's arguments (read)"},` +
			`"profile":{"type":"object","description":"a managed app's drafted profile, kiff.profile.v1, sent with its tools (tools)"},` +
			`"open_to":{"type":"object","additionalProperties":{"type":"string"},"description":"who a tool that sends mail writes to, where the person gave an address and their job writes to others too: the tool's name → the reason (tools; request with reuse). Where the job writes to that address alone, fix it in fixed_arguments and leave this out"},` +
			`"theirs":{"type":"string","description":"the address that the person said is where their own mail arrives, beside a mail tool fixed to it (tools; request with reuse). It's kept with this sign-in once they approve, as its mailbox, and their next taf needn't ask. Never a colleague's or a customer's"}},` +
			`"required":["action"]}`),
	}
}

// checkSetupReads says what's wrong with setup_reads, or "": each a tool's
// name, once, at most ten (planque's own bound).
func checkSetupReads(reads []string) string {
	if len(reads) > 10 {
		return "setup_reads names at most 10 of the vendor's read-only tools"
	}
	for i, r := range reads {
		if strings.TrimSpace(r) != r || r == "" || len(r) > 128 || slices.Contains(reads[:i], r) {
			return "setup_reads are the vendor's read-only tools, by the names it lists, each once"
		}
	}
	return ""
}

// MaxUses is the most tools a connection is asked for with (planque's own bound).
const MaxUses = 20

// checkUses says what's wrong with uses, or "": each a tool's slug, once, at most MaxUses.
func checkUses(uses []string) string {
	if len(uses) > MaxUses {
		return fmt.Sprintf("uses names at most %d tools", MaxUses)
	}
	for i, u := range uses {
		if !slugPattern.MatchString(u) || slices.Contains(uses[:i], u) {
			return "uses are the app's tools as search named them (their slug, such as GOOGLECALENDAR_LIST_EVENTS), each once"
		}
	}
	return ""
}

// slugPattern is a provider's tool slug.
var slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_]{0,127}$`)

// Call asks for a grant or reads one. What planque refuses comes back as a
// result the model can read and correct.
func (t *Tool) Call(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var in struct {
		Action string          `json:"action"`
		Server string          `json:"server"`
		API    json.RawMessage `json:"api"`
		Agent  string          `json:"agent"`
		Name   string          `json:"name"`
		// TafName is the taf's name for people, sent as agent_name.
		TafName string `json:"taf_name"`
		// Reuse is a connected grant whose sign-in a new taf\'s grant uses.
		Reuse  string          `json:"reuse"`
		Tools  json.RawMessage `json:"tools"`
		Grant  string          `json:"grant"`
		Tool   string          `json:"tool"`
		Cursor string          `json:"cursor"`
		Args   json.RawMessage `json:"arguments"`
		Q      string          `json:"q"`
		Apps   []string        `json:"apps"`
		Entry  string          `json:"entry"`
		// Uses are the app's tools the taf will use, as search named them
		// (their slugs), with request {entry}: the sign-in asks for only what
		// they need (gap 5 of kiff/tafs#476).
		Uses []string `json:"uses"`
		// SetupReads are Setup's own reads, by the vendor's tool names, on an
		// entry's first request: approved with the sign-in (kiff/planque#175).
		SetupReads []string `json:"setup_reads"`
		// NewSignIn asks for a sign-in or key of its own although the person
		// has the app connected: another account at the app, on their word.
		NewSignIn bool `json:"new_sign_in"`
		// Profile is a managed app's drafted profile, with tools (tools).
		Profile json.RawMessage `json:"profile"`
		// OpenTo is why a tool that sends mail may write to anyone, by the tool's name.
		OpenTo map[string]string `json:"open_to"`
		// Theirs is the address that the person called their own, one that a mail tool is fixed to.
		Theirs string `json:"theirs"`
		// Browser is a website taf's sites and currency, with request
		// {entry: browser@1}: planque's browser opens only those sites.
		Browser json.RawMessage `json:"browser"`
	}
	if err := json.Unmarshal(input, &in); err != nil {
		return tool.Result{Text: "the input must be {action, …}", IsError: true}, nil
	}
	path := "/v1/accounts/" + url.PathEscape(t.tenant) + "/grants"
	switch in.Action {
	case "grants":
		// The connections this agent asked for a taf's agent, so an
		// improvement adds to one instead of asking for another (kiff/tafs#138).
		// With no agent, every connection it asked for, each naming its agent:
		// a Setup that lost a taf's agent id finds it again (kiff/planque#49).
		at := "/v1/accounts/" + url.PathEscape(t.tenant) + "/asked-grants"
		// The runner's chat, never the model's: planque marks each grant this
		// chat asked for (asked_here), so Setup tells the person what it asked
		// here apart from what another chat asked.
		inChat := false
		if ref, ok := run.RefFrom(ctx); ok && sessionShape.MatchString(ref.Session) {
			inChat = in.Agent == ""
			at += "?session=" + url.QueryEscape(ref.Session)
		}
		if in.Agent != "" {
			if !pathSafe(in.Agent) {
				return tool.Result{Text: "grants takes the taf's agent id, or none for every connection you asked for", IsError: true}, nil
			}
			at = "/v1/accounts/" + url.PathEscape(t.tenant) + "/agents/" + url.PathEscape(in.Agent) + "/grants"
		}
		raw, refused, err := t.do(ctx, http.MethodGet, at, nil)
		if err != nil || refused != nil {
			return deref(refused), err
		}
		// With no chat named, and in a taf's own list, planque marks none as
		// asked here, which says nothing of who asked.
		if inChat {
			return tool.Result{Text: whoAsked(raw)}, nil
		}
		return tool.Result{Text: string(raw)}, nil
	case "request":
		byKey := len(in.API) > 0 && string(in.API) != "null"
		ways := 0
		for _, set := range []bool{in.Server != "", byKey, in.Entry != "", in.Reuse != ""} {
			if set {
				ways++
			}
		}
		// A taf with no app needs no connection: a request naming no app and no tools is refused with the draft
		// such a taf takes instead, under its agent id, and nothing is sent.
		if ways == 0 && (len(in.Tools) == 0 || string(in.Tools) == "null") && len(in.Uses) == 0 && len(in.SetupReads) == 0 &&
			(len(in.Browser) == 0 || string(in.Browser) == "null") && (in.Agent == "") != (in.Name == "") {
			return tool.Result{Text: noApp(newAgent(in.Agent, in.Name, in.TafName)), IsError: true, Code: tool.CodeCoachRequest}, nil
		}
		if ways != 1 || (in.Agent == "") == (in.Name == "") {
			return tool.Result{Text: "request needs one of server (an MCP server), api (a REST vendor by its key), entry (an app from search, such as connector:composio:gmail) or reuse (a connected grant whose sign-in to use), not two, and either name (a new taf's agent) or agent (an id already made); and tools, unless you connect first or name an entry", IsError: true, Code: tool.CodeCoachRequest}, nil
		}
		if in.Name != "" && tafName(in.TafName) == "" {
			// The approval names a new taf by it, never by its agent id.
			return tool.Result{Text: NoTafName, IsError: true}, nil
		}
		hasBrowser := len(in.Browser) > 0 && string(in.Browser) != "null"
		if hasBrowser != (in.Entry == BrowserEntry) {
			return tool.Result{Text: "browser {sites, currency?} goes with request {entry: \"" + BrowserEntry + "\"}, and that entry needs it", IsError: true}, nil
		}
		if in.Entry == BrowserEntry {
			// A website taf: planque's browser, limited to the sites the owner
			// named, with planque's own tools and profile.
			var b struct {
				Sites    []string        `json:"sites"`
				Acts     json.RawMessage `json:"acts"`
				Scope    json.RawMessage `json:"scope"`
				Currency string          `json:"currency"`
				Driver   *string         `json:"driver"`
				Chrome   *string         `json:"chrome_name"`
			}
			if json.Unmarshal(in.Browser, &b) != nil {
				return tool.Result{Text: "browser.sites are the hosts the owner named (e.g. [\"shop.example\"]); planque's browser opens only those", IsError: true}, nil
			}
			// Full access is the owner's to give, on the phone: never asked for here.
			if len(b.Scope) > 0 {
				return tool.Result{Text: NoScope, IsError: true}, nil
			}
			chrome := b.Driver != nil && *b.Driver == DriverExtension
			// No sites only in the owner's Chrome, for a job that only reads
			// under the Card limits: planque refuses it while they're off.
			if len(b.Sites) == 0 && !chrome {
				return tool.Result{Text: "browser.sites are the hosts the owner named (e.g. [\"shop.example\"]); planque's browser opens only those", IsError: true}, nil
			}
			if len(b.Acts) > 0 && string(b.Acts) != "null" {
				if msg := badActs(b.Acts, b.Sites, chrome); msg != "" {
					return tool.Result{Text: msg, IsError: true}, nil
				}
			}
			// The owner's own Chrome is asked for by name: without it, planque
			// runs the taf in its hosted browser whenever that's offered.
			if b.Driver != nil && *b.Driver != DriverExtension {
				return tool.Result{Text: "browser.driver is \"" + DriverExtension + "\" for the owner's own Chrome, or left out for planque's hosted browser", IsError: true}, nil
			}
			// A Chrome is named only for the owner's own Chrome, as the owner chose it.
			if b.Chrome != nil && (b.Driver == nil || *b.Chrome == "") {
				return tool.Result{Text: "browser.chrome_name goes with driver \"" + DriverExtension + "\": the paired Chrome the owner chose, as its name is listed", IsError: true}, nil
			}
			if len(in.Tools) == 0 || string(in.Tools) == "null" || string(in.Tools) == "[]" {
				return tool.Result{Text: "a website taf names its tools: browse_open and browse_read to read, browse_act to fill in and click, browse_checkout and browse_pay to pay, browse_hand and browse_hand_result to hand the person a step that is theirs (the owner's Chrome only), each {tool, title}", IsError: true}, nil
			}
			agent := newAgent(in.Agent, in.Name, in.TafName)
			ask := map[string]any{"agent": agent, "browser": in.Browser, "tools": in.Tools}
			if n := tafName(in.TafName); n != "" {
				ask["agent_name"] = n
			}
			body, _ := json.Marshal(forWhom(ctx, withSession(ctx, ask)))
			raw, refused, err := t.do(ctx, http.MethodPost, "/v1/accounts/"+url.PathEscape(t.tenant)+"/catalog/"+url.PathEscape(BrowserEntry)+"/grants", body)
			if err != nil || refused != nil {
				return deref(refused), err
			}
			var made struct {
				Grant grantView `json:"grant"`
			}
			if err := json.Unmarshal(raw, &made); err != nil || made.Grant.ID == "" {
				if json.Unmarshal(raw, &made.Grant) != nil || made.Grant.ID == "" {
					return tool.Result{}, fmt.Errorf("planque: an answer that isn't a grant")
				}
			}
			made.Grant.Agent = agent
			b2, _ := json.Marshal(made.Grant)
			return tool.Result{Text: string(b2)}, nil
		}
		if in.Entry != "" {
			// An app from search is connected by its catalog entry: planque
			// sets up its sign-in, and its tools are listed once the owner
			// signed in, to be asked for then with tools {grant, tools}.
			if !pathSafe(in.Entry) {
				return tool.Result{Text: "entry is a catalog entry as search gives it, such as connector:composio:gmail", IsError: true}, nil
			}
			if len(in.Tools) > 0 && string(in.Tools) != "null" && string(in.Tools) != "[]" {
				return tool.Result{Text: "request {entry} connects the app first, with no tools: once the owner signed in, pick them with catalog {grant} and ask with tools {grant, tools}", IsError: true}, nil
			}
			agent := newAgent(in.Agent, in.Name, in.TafName)
			ask := map[string]any{"agent": agent}
			if n := tafName(in.TafName); n != "" {
				ask["agent_name"] = n
			}
			if len(in.Uses) > 0 {
				if msg := checkUses(in.Uses); msg != "" {
					return tool.Result{Text: msg, IsError: true}, nil
				}
				ask["tools"] = in.Uses
			}
			if len(in.SetupReads) > 0 {
				if msg := checkSetupReads(in.SetupReads); msg != "" {
					return tool.Result{Text: msg, IsError: true}, nil
				}
				ask["setup_reads"] = in.SetupReads
			}
			if in.NewSignIn {
				ask["new_sign_in"] = true
			}
			body, _ := json.Marshal(forWhom(ctx, withSession(ctx, ask)))
			raw, refused, err := t.do(ctx, http.MethodPost, "/v1/accounts/"+url.PathEscape(t.tenant)+"/catalog/"+url.PathEscape(in.Entry)+"/grants", body)
			if err != nil || refused != nil {
				return deref(refused), err
			}
			// planque answers a catalog grant wrapped, {grant, needs_key}, and a
			// reviewed entry may answer it flat: either is read.
			var made struct {
				Grant grantView `json:"grant"`
			}
			if err := json.Unmarshal(raw, &made); err != nil || made.Grant.ID == "" {
				if json.Unmarshal(raw, &made.Grant) != nil || made.Grant.ID == "" {
					return tool.Result{}, fmt.Errorf("planque: an answer that isn't a grant")
				}
			}
			made.Grant.Agent, made.Grant.Next = agent, nextStep(grantOf(raw))
			b, _ := json.Marshal(made.Grant)
			// The app's guide comes with its connection, as data, so it's read before the tools are picked.
			if g := t.guide(ctx, in.Entry, true); g != nil {
				var out map[string]any
				if json.Unmarshal(b, &out) == nil {
					out["guide"] = g
					b, _ = json.Marshal(out)
				}
			}
			return tool.Result{Text: string(b)}, nil
		}
		if len(in.Uses) > 0 {
			return tool.Result{Text: "uses goes with request {entry}: the app's tools the taf will use, as search named them", IsError: true}, nil
		}
		connectFirst := len(in.Tools) == 0 || string(in.Tools) == "null" || string(in.Tools) == "[]"
		if len(in.SetupReads) > 0 {
			// A server connected first takes them too, approved with the sign-in;
			// a key, a reused sign-in or tools at once take them with the tools.
			if !connectFirst || byKey || in.Reuse != "" {
				return tool.Result{Text: "setup_reads goes with a first request that connects first (request {server} or {entry}, no tools): with tools at once, a key or reuse, put them on the tools (tools: [{…, setup_reads: true}])", IsError: true}, nil
			}
			if msg := checkSetupReads(in.SetupReads); msg != "" {
				return tool.Result{Text: msg, IsError: true}, nil
			}
		}
		tools := in.Tools
		if len(tools) == 0 || string(tools) == "null" || string(tools) == "[]" {
			if byKey {
				// A key request with no tools is never declared, so the owner would approve the key, then the Card.
				return tool.Result{Text: NoKeyTools, IsError: true}, nil
			}
			tools = json.RawMessage("[]") // connect first
		}
		if msg := untitled(tools); msg != "" {
			return tool.Result{Text: msg, IsError: true}, nil
		}
		// A name makes a new id here (kiff/tafs#78); an agent id is sent as
		// given, for Setups whose instructions still make their own.
		agent := newAgent(in.Agent, in.Name, in.TafName)
		ask := map[string]any{"server": in.Server, "agent": agent, "tools": tools}
		if len(in.SetupReads) > 0 {
			ask["setup_reads"] = in.SetupReads
		}
		if in.Reuse != "" {
			// The account's sign-in to that vendor, as a connected grant has it: the
			// owner approves the tools alone, with no new sign-in or key (kiff/tafs#476).
			if !pathSafe(in.Reuse) {
				return tool.Result{Text: "reuse is a connected grant's id, as grants lists it", IsError: true}, nil
			}
			ask = map[string]any{"reuse": in.Reuse, "agent": agent, "tools": tools}
			if !connectFirst && t.managed(ctx, in.Reuse) {
				return t.reuseManaged(ctx, in.Reuse, agent, tafName(in.TafName), tools, in.Profile, in.OpenTo, in.Theirs)
			}
		}
		if byKey {
			// planque reads the description into a snapshot the owner approves,
			// and takes the key from the owner's phone (kiff/planque#64).
			ask = map[string]any{"kind": "api_key", "api": in.API, "agent": agent, "tools": tools}
		}
		if n := tafName(in.TafName); n != "" {
			ask["agent_name"] = n
		}
		if in.NewSignIn && in.Reuse == "" {
			ask["new_sign_in"] = true
		}
		body, _ := json.Marshal(forWhom(ctx, withSession(ctx, ask)))
		res, err := t.setTools(ctx, path, body, tools)
		if err != nil || res.IsError {
			return res, err
		}
		var g grantView
		_ = json.Unmarshal([]byte(res.Text), &g)
		g.Agent = agent
		b, _ := json.Marshal(g)
		return tool.Result{Text: string(b)}, nil
	case "describe":
		// A key vendor's operations, as planque names them, before any grant: the request then names the job's
		// operations by them, so it's declared and the key and the Card are one approval. Nothing is kept.
		if len(in.API) == 0 || string(in.API) == "null" {
			return tool.Result{Text: "describe needs api {url, auth}: the vendor's published OpenAPI description and where the key goes", IsError: true}, nil
		}
		ask := map[string]any{"api": in.API}
		if q := strings.TrimSpace(in.Q); q != "" {
			// A big API (hundreds of operations) is described by words from the job: at most 50, best first.
			ask["q"] = q
		}
		body, _ := json.Marshal(withSession(ctx, ask)) // the app's guide comes with them, and isn't sent to this chat again
		raw, refused, err := t.do(ctx, http.MethodPost, "/v1/accounts/"+url.PathEscape(t.tenant)+"/api/operations", body)
		if err != nil || refused != nil {
			return deref(refused), err
		}
		return tool.Result{Text: string(raw)}, nil
	case "search":
		// Tools across apps by words, each with its app as it stands, before
		// any connection (kiff/planque#87): planque's own search, as the agent.
		q := strings.TrimSpace(in.Q)
		if q == "" || len(q) > 200 {
			return tool.Result{Text: "search needs q, a few words from the job, at most 200 characters", IsError: true}, nil
		}
		if len(in.Apps) > 20 {
			return tool.Result{Text: "search takes at most 20 apps", IsError: true}, nil
		}
		for _, a := range in.Apps {
			if a == "" || strings.ContainsAny(a, "/?#,& ") {
				return tool.Result{Text: "apps are app slugs as the catalog names them, such as gmail", IsError: true}, nil
			}
		}
		return t.search(ctx, q, in.Apps, in.Cursor)
	case "events":
		// An app's events, before connecting (by its catalog entry) or once
		// connected (by the grant), so an event is picked as an action is.
		if (in.Entry == "") == (in.Grant == "") {
			return tool.Result{Text: "events needs entry (an app's catalog entry, from search) or grant (a connection), not both", IsError: true}, nil
		}
		at := "/v1/accounts/" + url.PathEscape(t.tenant)
		switch {
		case in.Entry != "":
			if !pathSafe(in.Entry) {
				return tool.Result{Text: "entry is a catalog entry as search gives it, such as connector:composio:gmail", IsError: true}, nil
			}
			at += "/catalog/" + url.PathEscape(in.Entry) + "/events"
		default:
			if !pathSafe(in.Grant) {
				return tool.Result{Text: "events needs the grant's id", IsError: true}, nil
			}
			at += "/grants/" + url.PathEscape(in.Grant) + "/events"
		}
		if in.Cursor != "" {
			at += "?cursor=" + url.QueryEscape(in.Cursor)
		}
		raw, refused, err := t.do(ctx, http.MethodGet, at, nil)
		if err != nil || refused != nil {
			return deref(refused), err
		}
		return tool.Result{Text: string(raw)}, nil
	case "guide":
		// One app's guide, as data, before it is offered: only the guide is
		// read, and an app with none answers so, plainly, not as a failure.
		if !pathSafe(in.Entry) {
			return tool.Result{Text: "guide needs entry, a catalog entry as search gives it, such as connector:composio:gmail", IsError: true}, nil
		}
		g := t.guide(ctx, in.Entry, true)
		if g == nil {
			b, _ := json.Marshal(map[string]any{"entry": in.Entry, "guide": nil, "note": NoGuide})
			return tool.Result{Text: string(b)}, nil
		}
		b, _ := json.Marshal(struct {
			*Guide
			Note string `json:"guides_note"`
		}{g, GuideNote})
		return tool.Result{Text: string(b)}, nil
	case "status", "catalog", "tools", "read", "reads_again", "withdraw", "forget":
		if !pathSafe(in.Grant) {
			return tool.Result{Text: in.Action + " needs the grant's id", IsError: true}, nil
		}
		at := path + "/" + url.PathEscape(in.Grant)
		switch in.Action {
		case "catalog":
			return t.catalog(ctx, at+"/catalog", in.Tool, in.Q, in.Cursor)
		case "withdraw":
			// What the owner turned down ends now, not after its days, and
			// tools declared for it leave KIFF (kiff/planque#175).
			return t.grant(ctx, http.MethodDelete, at+"/tools", nil)
		case "forget":
			// Where their mail arrives, on every connection on this sign-in. What they approved stays.
			if _, refused, err := t.do(ctx, http.MethodDelete, at+"/receives-at", nil); err != nil || refused != nil {
				return deref(refused), err
			}
			return tool.Result{Text: "The address is forgotten on this sign-in, so the next taf asks for one. What they approved before stays as it is."}, nil
		case "reads_again":
			// Setup's reads asked again on a connected grant, and nothing
			// more: the owner's approval of it re-issues Setup's read Card,
			// where they may say a read only reads. planque takes the asking
			// agent from this key, never from the model.
			if len(in.SetupReads) == 0 {
				return tool.Result{Text: "reads_again needs setup_reads: the closed reads to ask for, by the vendor's tool names", IsError: true, Code: tool.CodeCoachRequest}, nil
			}
			if msg := checkSetupReads(in.SetupReads); msg != "" {
				return tool.Result{Text: msg, IsError: true, Code: tool.CodeCoachRequest}, nil
			}
			body, _ := json.Marshal(withSession(ctx, map[string]any{"setup_reads": in.SetupReads}))
			return t.reasked(ctx, at+"/setup-reads", body)
		case "read":
			// A tool the owner approved for Setup to read (setup_reads), by
			// the name the grant lists (kiff/tafs#174). It goes through KIFF's
			// gateway like any call, decided on Setup's own read Card, so it
			// has a permit, a receipt and a line in the Record (kiff/tafs#138).
			if in.Tool == "" {
				return tool.Result{Text: "read needs the tool, by the name the grant lists, and its arguments", IsError: true}, nil
			}
			if t.reads == nil {
				return tool.Result{Text: "reads go through KIFF's gateway, and none is set up here", IsError: true}, nil
			}
			args := in.Args
			if len(args) == 0 || string(args) == "null" {
				args = json.RawMessage("{}")
			}
			return t.read(ctx, in.Tool, args)
		case "tools":
			if len(in.Tools) == 0 || in.Tools[0] != '[' || string(in.Tools) == "[]" {
				return tool.Result{Text: "tools needs the taf's tools, from the grant's catalog", IsError: true}, nil
			}
			if msg := untitled(in.Tools); msg != "" {
				return tool.Result{Text: msg, IsError: true}, nil
			}
			ask := toWhom(ctx, in.Tools, in.OpenTo, in.Theirs)
			if len(in.Profile) > 0 && string(in.Profile) != "null" {
				if in.Profile[0] != '{' {
					return tool.Result{Text: "profile is an object, kiff.profile.v1", IsError: true}, nil
				}
				// A managed app's tools come with the profile the owner
				// approves with them (planque's managed connectors, step 5).
				ask["profile"] = in.Profile
			}
			body, _ := json.Marshal(ask)
			return t.setTools(ctx, at+"/tools", body, in.Tools)
		}
		return t.grant(ctx, http.MethodGet, at, nil)
	}
	// describe is gone (kiff/planque#23): nothing is read from the owner's
	// account before they approve the tools that read it. Ask which mode.
	return tool.Result{Text: "action is request, status, catalog, tools, read, reads_again, withdraw, forget, grants, search, events, guide or describe", IsError: true}, nil
}

// NoKeyTools refuses a key request with no tools: it would never be
// declared, and the owner would approve the key, then the Card.
const NoKeyTools = "a key request (api) names the job's operations as tools, by the names describe {api} gives, never none: only then is it declared, and the owner approves the key and the Card in one approval. Call describe with the same api first"

// NoScope refuses a browser request that carries a scope: full access is
// signed only in the owner's approval on the phone, never asked for by Coach.
const NoScope = "browser.scope is never sent: full access is given only in the owner's approval on the phone. Name the sites the job writes on, with their kinds in acts, and ask again"

// actKinds are the kinds of write a named site has under the Card limits.
var actKinds = map[string]bool{"sign_in": true, "submit": true, "upload": true}

// badActs checks browser.acts: only in the owner's Chrome, an object of named
// sites to their kinds of write, each kind once. Empty when it's fine.
func badActs(raw json.RawMessage, sites []string, chrome bool) string {
	const shape = "browser.acts goes with driver \"extension\" under the Card limits: each named site to its kinds of write, sign_in, submit or upload, each once ({\"shop.example\": [\"sign_in\", \"submit\"]}), [] for one it only reads, and only sites in browser.sites"
	if !chrome {
		return shape
	}
	var acts map[string][]string
	if json.Unmarshal(raw, &acts) != nil {
		return shape
	}
	named := map[string]bool{}
	for _, s := range sites {
		named[s] = true
	}
	for site, kinds := range acts {
		if !named[site] || kinds == nil {
			return shape
		}
		seen := map[string]bool{}
		for _, k := range kinds {
			if !actKinds[k] || seen[k] {
				return shape
			}
			seen[k] = true
		}
	}
	return ""
}

// BrowserEntry is planque's browser in its catalog: a taf that works on
// websites, limited to the sites the owner named.
const BrowserEntry = "browser@1"

// DriverExtension asks planque to run a website taf in the owner's own Chrome
// (the tafs extension) instead of its hosted browser.
const DriverExtension = "extension"

// A website taf's way, as its grant says it (grantView.Way).
const (
	WayChrome = "chrome"
	WayHosted = "hosted"
)

// NoTafName is the refusal of a new taf's request without taf_name.
const NoTafName = "request with name (a new taf) also needs taf_name, the taf's name as the owner will read it: the approval names the taf by it, never by its agent id. Nothing was sent: add it and ask again."

// noApp is the refusal of a request that names no app and no tools: a taf
// with no app needs no connection, and is drafted under agent with no Card.
func noApp(agent string) string {
	return fmt.Sprintf("Nothing was sent: a taf with no app needs no connection, so never request one for it. "+
		"Draft it with kiff_draft submit {agent_id: %q, label, no_tools: true, cards: []} and show an approval with its draft alone. "+
		"A taf that calls an app requests it with one of server, api, entry or reuse.", agent)
}

// untitled is the refusal of tools any of which has no tool or no title: the
// owner's approval, KIFF's Card and the record name each tool by its title,
// so nothing is asked without one. Empty when every tool has both.
func untitled(tools json.RawMessage) string {
	var list []struct {
		Tool  string `json:"tool"`
		Title string `json:"title"`
	}
	if json.Unmarshal(tools, &list) != nil {
		return "tools is a list of {tool, title, …}"
	}
	var missing []string
	for _, t := range list {
		switch {
		case strings.TrimSpace(t.Tool) == "":
			return "each tool needs tool, the vendor's tool name as the catalog lists it"
		case strings.TrimSpace(t.Title) == "":
			missing = append(missing, t.Tool)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "each tool needs a title, what it does in the owner's words and language on one line: the owner's approval names the tool by it, never by its name. " +
		strings.Join(missing, ", ") + " has none. Nothing was sent: add the titles and ask again."
}

// pathSafe says whether an id the model gives can go into planque's path as
// one segment: no separator, no query or fragment, and never a dot segment.
func pathSafe(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/?#")
}

// MaxStated is how many of a session's grants State looks up: the latest.
const MaxStated = 8

// State is where each grant the session's components name stands now, as
// planque says: what the agent would read with status, without a turn.
func (t *Tool) State(ctx context.Context, shown []json.RawMessage) (string, error) {
	grants := tool.Named(shown, "grant", MaxStated)
	if len(grants) == 0 {
		return "", nil
	}
	path := "/v1/accounts/" + url.PathEscape(t.tenant) + "/grants/"
	// Each grant is read at once, not one after another: a run's start waits
	// for the slowest, not their sum. The lines keep the grants' order.
	lines := make([]string, len(grants))
	tool.Each(len(grants), MaxStated, func(i int) {
		id := grants[i]
		if !pathSafe(id) {
			return
		}
		res, err := t.grant(ctx, http.MethodGet, path+url.PathEscape(id), nil)
		switch {
		case err != nil:
			lines[i] = fmt.Sprintf("- %s: planque didn't answer now\n", id)
		case res.IsError:
			lines[i] = fmt.Sprintf("- %s: %s\n", id, res.Text)
		default:
			lines[i] = fmt.Sprintf("- %s\n", res.Text)
		}
	})
	var b strings.Builder
	b.WriteString("planque's grants in this conversation, as planque says now (status {grant} gives the same):\n")
	for _, l := range lines {
		b.WriteString(l)
	}
	return b.String(), nil
}

// AskedElsewhere is what a listed connection says when another chat asked for it
// and nobody has given it yet: it's that chat's taf, under that taf's name. Coach
// went on with one, name and all, for somebody who had asked for another job (22
// Dec). planque marks them (asked_here); said here as what it means.
const AskedElsewhere = "another chat asked for this, for the taf it names, and the owner hasn't given it yet. It isn't this chat's: say it's waiting and ask whether they want to go on with it, or ask for this job's own connection, under this job's own name"

// whoAsked is planque's listing of the connections asked for, each that another
// chat asked for and that still waits saying so (AskedElsewhere). A connection the
// account has is left as it is: its sign-in is there to reuse, whoever asked. As
// listed when it can't be read.
func whoAsked(raw []byte) string {
	var list, grant map[string]json.RawMessage
	var grants []json.RawMessage
	if json.Unmarshal(raw, &list) != nil || json.Unmarshal(list["grants"], &grants) != nil {
		return string(raw)
	}
	elsewhere, _ := json.Marshal(AskedElsewhere)
	for i, g := range grants {
		var v struct {
			Status string `json:"status"`
			Here   *bool  `json:"asked_here"`
		}
		grant = nil
		if json.Unmarshal(g, &v) != nil || json.Unmarshal(g, &grant) != nil || v.Here == nil || *v.Here {
			continue
		}
		if v.Status == "pending" || v.Status == "approved" || v.Status == "signed_in" {
			grant["asked_elsewhere"] = elsewhere
			grants[i], _ = json.Marshal(grant)
		}
	}
	list["grants"], _ = json.Marshal(grants)
	out, _ := json.Marshal(list)
	return string(out)
}

// tafName is the taf's name as planque takes it (agent_name): one line, its
// spaces trimmed, at most 60 characters, or "" for none.
func tafName(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 60 {
		s = strings.TrimSpace(string(r[:60]))
	}
	return s
}

// newAgent is the agent a request is for: agent as given, or for a new taf
// (name set) a new id made from its taf_name, so the agent always carries
// the taf's own name, never a name the model made up beside it.
func newAgent(agent, name, taf string) string {
	if name == "" {
		return agent
	}
	return AgentID(cmp.Or(tafName(taf), name))
}

// AgentID is a new KIFF agent id from the name the model gave: the name as
// an id (lowercase letters, digits and dashes) and a random part, at most 40
// characters. The random part (40 bits) comes from here, not the model,
// which repeats its "random" choices across Setups (kiff/tafs#78).
func AgentID(name string) string {
	var b strings.Builder
	dash := false
	lower := strings.ToLower(name)
	for k, v := range twoLetters {
		lower = strings.ReplaceAll(lower, string(k), v)
	}
	for _, r := range lower {
		if i := strings.IndexRune(accented, r); i >= 0 {
			r = rune(plain[len([]rune(accented[:i]))])
		}
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		default:
			dash = true
		}
	}
	base := b.String()
	if len(base) > 31 {
		base = strings.TrimRight(base[:31], "-")
	}
	if base == "" {
		base = "taf"
	}
	return base + "-" + strings.ToLower(rand.Text()[:8])
}

// accented letters an owner's name for a taf may have, and the plain
// letters an id carries for them, in order.
const (
	accented = "áàâäãåąéèêëęíìîïóòôöõøúùûüñńçćýÿłśźżšžčřďťň"
	plain    = "aaaaaaaeeeeeiiiioooooouuuunnccyylszzszcrdtn"
)

// twoLetters are the letters an id carries as two (ß is ss, æ is ae).
var twoLetters = map[rune]string{'ß': "ss", 'æ': "ae", 'œ': "oe"}

// grantView is what the model reads of a grant: what the owner sees and
// where it stands, nothing more. Agent is set on a request: the taf's KIFF
// agent id, with its random part.
type grantView struct {
	ID      string `json:"id"`
	Agent   string `json:"agent,omitempty"`
	Status  string `json:"status"`
	Text    string `json:"text,omitempty"`
	Account string `json:"account,omitempty"`
	// AccountName is what a managed app calls the account: the name somebody signs in with. Mailbox is an address that their
	// mailbox there is known to receive on, and planque says it only where it knows.
	AccountName string   `json:"account_name,omitempty"`
	Mailbox     string   `json:"mailbox,omitempty"`
	Tools       []string `json:"tools,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	// OnDemand: the app's sign-in was set up on an owner's pick, not by an
	// operator (kiff/planque#87): the taf's writes and money ask the owner by
	// default. Custody says who holds the sign-in: provider or planque.
	OnDemand bool   `json:"on_demand,omitempty"`
	Custody  string `json:"custody,omitempty"`
	// Declared: a key grant's tools are in KIFF while it waits for its key,
	// usable only once the key is in. Coach drafts the Card over them then,
	// so the key sheet signs the key and the Card together.
	Declared bool `json:"declared,omitempty"`
	// UsualAccess: planque couldn't narrow the app's sign-in to the taf's
	// tools, so it asks for more access than the taf uses (planque keeps it on
	// the request's connector). Coach says so before the owner signs in, and
	// never calls the connection read-only (kiff/tafs connect-an-app@28).
	UsualAccess bool `json:"usual_access,omitempty"`
	// Way is where a website taf's grant runs, as planque made it: "chrome"
	// (the owner's own Chrome, named by Chrome) or "hosted" (planque's hosted
	// browser). Coach tells the owner this way, never the one it meant to ask
	// for: with both offered, a request that names no driver runs hosted.
	Way    string `json:"way,omitempty"`
	Chrome string `json:"chrome_name,omitempty"`
	// Next is what follows, said where Coach is when it needs it (nextStep), and never by planque.
	Next string `json:"next,omitempty"`
}

// ToTheDraft, ToTheSignIn and ToItsTools are what follows a connection that a draft's one approval can carry, which planque
// says of it (job_connection), a browser's too; one its owner hasn't signed in to; and one they just did. Any other's answer
// says nothing here.
const (
	ToItsTools = "Signed in. Show the owner nothing for it: choose its tools from catalog {grant} and set them with tools {grant, tools}."
	ToTheDraft = "Show no approval for it. Once every app the job needs is signed in with its tools set, draft the taf's Cards over them (kiff_draft submit): " +
		"its answer names what the owner approves, once for the whole job."
	ToTheSignIn = "Show approval {grant}, with no draft: its button opens the app's own sign-in, and it gives the taf nothing yet. An app each has one, and those of a job go together."
)

// grantOf is the grant in a catalog request's answer, wrapped or flat.
func grantOf(raw []byte) []byte {
	var made struct {
		Grant json.RawMessage `json:"grant"`
	}
	if json.Unmarshal(raw, &made) == nil && len(made.Grant) > 0 {
		return made.Grant
	}
	return raw
}

// nextStep says what follows a grant, from planque's own view of it: job_connection is there while the connection is
// signed in, with its tools set, and waits for nothing but a yes. A taf over two shops took five of them (23 Dec): each
// app's tools were shown for approval before Coach had met the draft whose one approval carries them all.
func nextStep(raw []byte) string {
	var g struct {
		Status        string          `json:"status"`
		SignedIn      bool            `json:"signed_in"`
		JobConnection json.RawMessage `json:"job_connection"`
		Request       struct {
			Tools []struct {
				SetupReads bool `json:"setup_reads"`
			} `json:"tools"`
		} `json:"request"`
	}
	_ = json.Unmarshal(raw, &g)
	given := false // a tool of the taf's, and not only what Coach reads while it sets up
	for _, t := range g.Request.Tools {
		given = given || !t.SetupReads
	}
	switch {
	case len(g.JobConnection) > 0 && string(g.JobConnection) != "null":
		return ToTheDraft
	case g.Status == "listed":
		return ToItsTools
	case g.Status == "pending" && !g.SignedIn && !given:
		return ToTheSignIn
	}
	return ""
}

// UnmarshalJSON reads planque's grant, with its connector's usual_access and
// a website taf's way lifted to the top, where the model reads them.
func (g *grantView) UnmarshalJSON(b []byte) error {
	type plain grantView
	var v struct {
		plain
		Request struct {
			Connector struct {
				UsualAccess bool `json:"usual_access"`
			} `json:"connector"`
			Browser *struct {
				Driver     string `json:"driver"`
				ChromeName string `json:"chrome_name"`
			} `json:"browser"`
		} `json:"request"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*g = grantView(v.plain)
	g.UsualAccess = g.UsualAccess || v.Request.Connector.UsualAccess
	if br := v.Request.Browser; br != nil {
		g.Way, g.Chrome = WayHosted, ""
		if br.Driver == DriverExtension {
			g.Way, g.Chrome = WayChrome, br.ChromeName
		}
	}
	return nil
}

// AgentHolds says whether planque holds any grant for agent, in any state:
// connected, waiting for the owner or a key, or ended. A taf's agent holds
// the grant Coach asked for it, so an agent with none is one no connection
// was ever asked for: a draft for it gives Cards to an agent that can call
// nothing (tool/drafts).
func (t *Tool) AgentHolds(ctx context.Context, agent string) (bool, error) {
	if !pathSafe(agent) {
		return false, fmt.Errorf("planque: an agent id that can't be in a path")
	}
	raw, refused, err := t.do(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(t.tenant)+"/agents/"+url.PathEscape(agent)+"/grants", nil)
	if err != nil {
		return false, err
	}
	if refused != nil {
		return false, fmt.Errorf("planque: %s", refused.Text)
	}
	var list struct {
		Grants []json.RawMessage `json:"grants"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return false, fmt.Errorf("planque: an agent's grants: %w", err)
	}
	return len(list.Grants) > 0, nil
}

// AgentGrantTools is each of agent's grants in every state, with the KIFF
// name of each of its tools, leaving out its own reads (setup_reads) and any
// tool listed with no KIFF name: what a Card may name once the grant is
// connected (tool.GrantTools).
func (t *Tool) AgentGrantTools(ctx context.Context, agent string) ([]tool.GrantTools, error) {
	if !pathSafe(agent) {
		return nil, fmt.Errorf("planque: an agent id that can't be in a path")
	}
	raw, refused, err := t.do(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(t.tenant)+"/agents/"+url.PathEscape(agent)+"/grants", nil)
	if err != nil {
		return nil, err
	}
	if refused != nil {
		return nil, fmt.Errorf("planque: %s", refused.Text)
	}
	var list struct {
		Grants []struct {
			ID     string `json:"id"`
			Vendor string `json:"vendor"`
			Status string `json:"status"`
			Title  string `json:"title"`
			Tools  []struct {
				Name       string `json:"name"`
				Tool       string `json:"tool"`
				SetupReads *bool  `json:"setup_reads"`
			} `json:"tools"`
			JobConnection json.RawMessage `json:"job_connection"`
		} `json:"grants"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("planque: an agent's grants: %w", err)
	}
	out := make([]tool.GrantTools, 0, len(list.Grants))
	for _, g := range list.Grants {
		gt := tool.GrantTools{ID: g.ID, Vendor: g.Vendor, Status: g.Status, Connection: g.JobConnection, Title: cmp.Or(g.Title, g.Vendor)}
		for _, tl := range g.Tools {
			if (tl.SetupReads != nil && *tl.SetupReads) || tl.Name == "" || slices.Contains(gt.Names, tl.Name) {
				continue
			}
			gt.Names = append(gt.Names, tl.Name)
			gt.Tools = append(gt.Tools, tool.GrantTool{Tool: tl.Tool, Name: tl.Name})
		}
		out = append(out, gt)
	}
	return out, nil
}

// grant calls planque and answers with the grant it returns.
func (t *Tool) grant(ctx context.Context, method, path string, body []byte) (tool.Result, error) {
	raw, refused, err := t.do(ctx, method, path, body)
	if err != nil || refused != nil {
		return deref(refused), err
	}
	var g grantView
	if err := json.Unmarshal(raw, &g); err != nil || g.ID == "" {
		return tool.Result{}, fmt.Errorf("planque: an answer that isn't a grant")
	}
	g.Next = nextStep(raw)
	b, _ := json.Marshal(g)
	return tool.Result{Text: string(b)}, nil
}

// refusedAs is how a request that planque refuses for what's in it begins, before planque's words.
var refusedAs = fmt.Sprintf(answered, http.StatusBadRequest, "")

// setTools posts a request with a taf's tools. Refused for what's in it, it comes back with the tools as they were sent:
// planque names all that's wrong with them at once, so the rest is right as it stands, and written anew from memory it
// came back wrong.
func (t *Tool) setTools(ctx context.Context, path string, body []byte, tools json.RawMessage) (tool.Result, error) {
	res, err := t.grant(ctx, http.MethodPost, path, body)
	if err == nil && res.IsError && string(tools) != "[]" && strings.HasPrefix(res.Text, refusedAs) {
		if gave := personGave(ctx); len(gave) > 0 && strings.Contains(res.Text, "open_to") {
			res.Text += "\nWhat the person gave in this chat: " + strings.Join(gave, ", ") + "."
		}
		res.Text += "\nYour tools, as you sent them. Change only what's named above, and send the rest as it stands here: " + string(tools) + "\n"
	}
	return res, err
}

// managed is whether a connection is through planque's managed connector, whose sign-in is used again before its tools are set.
func (t *Tool) managed(ctx context.Context, grant string) bool {
	raw, refused, err := t.do(ctx, http.MethodGet, "/v1/accounts/"+url.PathEscape(t.tenant)+"/grants/"+url.PathEscape(grant), nil)
	var g struct {
		Entry string `json:"entry"`
	}
	return err == nil && refused == nil && json.Unmarshal(raw, &g) == nil && strings.HasPrefix(g.Entry, "connector:")
}

// reuseManaged is a request with tools on a managed app's sign-in: planque takes the sign-in first and its tools after, so both
// are asked here, and whoever asked for them together isn't sent back to ask twice.
func (t *Tool) reuseManaged(ctx context.Context, reuse, agent, name string, tools, prof json.RawMessage, openTo map[string]string, theirs string) (tool.Result, error) {
	ask := map[string]any{"reuse": reuse, "agent": agent, "tools": []any{}}
	if name != "" {
		ask["agent_name"] = name
	}
	body, _ := json.Marshal(forWhom(ctx, withSession(ctx, ask)))
	grants := "/v1/accounts/" + url.PathEscape(t.tenant) + "/grants"
	res, err := t.grant(ctx, http.MethodPost, grants, body)
	if err != nil || res.IsError {
		return res, err
	}
	var g grantView
	if json.Unmarshal([]byte(res.Text), &g) != nil || g.ID == "" {
		return res, nil
	}
	set := toWhom(ctx, tools, openTo, theirs)
	if len(prof) > 0 && prof[0] == '{' {
		set["profile"] = prof
	}
	body, _ = json.Marshal(set)
	res, err = t.setTools(ctx, grants+"/"+url.PathEscape(g.ID)+"/tools", body, tools)
	if err != nil {
		return res, err
	}
	if res.IsError {
		res.Text = "The sign-in is on the taf's connection " + g.ID + ", for agent " + agent + ", and its tools aren't set: " + strings.TrimSpace(res.Text) + " Set them with tools {grant: \"" + g.ID + "\", tools}; don't request it again."
		return res, nil
	}
	if json.Unmarshal([]byte(res.Text), &g) == nil {
		g.Agent = agent
		b, _ := json.Marshal(g)
		res.Text = string(b)
	}
	return res, nil
}

// read answers with the vendor's own answer to a setup_reads read, through
// KIFF's gateway: its text, bounded like the catalog, and whether it was an
// error (the vendor's, or KIFF's refusal).
func (t *Tool) read(ctx context.Context, name string, args json.RawMessage) (tool.Result, error) {
	res, err := t.reads.Call(ctx, name, args)
	if err != nil {
		return tool.Result{}, err
	}
	text := res.Text
	if len(text) > MaxCatalog {
		text = text[:MaxCatalog] + " …(shortened)"
	}
	if res.IsError && closedSaid.MatchString(text) {
		text += "\n" + ClosedRead
	}
	// The connection's code for refusing the read, as the gateway tool took it from KIFF: what reads the call goes by it.
	return tool.Result{Text: text, IsError: res.IsError, Code: res.Code}, nil
}

// closedSaid is KIFF's code in its refusal's words ("Refused by KIFF
// (blocked: mandate_category_closed). …"): a code, never words to match.
var closedSaid = regexp.MustCompile(`\bmandate_category_closed\b`)

// ClosedRead follows a setup read KIFF refused as closed on the reader Card.
// What's closed is the owner's to open: Setup says what it couldn't look at,
// goes on, and asks for the read only on their yes, in this chat.
const ClosedRead = "This setup read is closed until the owner opens it. Tell them in one plain sentence what you couldn't look at and that they can let you, and go on meanwhile from what the app lists " +
	"(\"I couldn't look at how its details are read, so I'm setting it up from what the app lists. I can ask you to open it if you'd like me to check\"), naming only the arguments the vendor's input schema declares. " +
	"Only if they say yes, ask with reads_again {grant, setup_reads: [this tool]}, then show {type: \"approval\", grant}. If they say no or don't answer it, go on without it and don't raise it again. " +
	"Don't call it again before they approve, never say the refusal's name, and never send the owner to a Card screen, Settings or anywhere outside this chat."

// reasked answers planque's re-ask of Setup's reads: the grant, that it
// waits for the owner (reads_pending), and the reads asked.
func (t *Tool) reasked(ctx context.Context, path string, body []byte) (tool.Result, error) {
	raw, refused, err := t.do(ctx, http.MethodPost, path, body)
	if err != nil || refused != nil {
		return deref(refused), err
	}
	var a struct {
		ID         string   `json:"id"`
		Status     string   `json:"status"`
		SetupReads []string `json:"setup_reads"`
	}
	if err := json.Unmarshal(raw, &a); err != nil || a.ID == "" {
		return tool.Result{}, fmt.Errorf("planque: an answer that isn't a grant's re-ask")
	}
	b, _ := json.Marshal(a)
	return tool.Result{Text: string(b)}, nil
}

// The catalog goes into the model's context, as the vendor wrote it: it is
// bounded, and says when it was shortened.
const (
	MaxDescription = 1000      // characters of one tool's description
	MaxCatalog     = 100 << 10 // bytes of the whole catalog
)

type catalogTool struct {
	Name string `json:"name"`
	// Slug is a managed app's tool as its provider names it
	// (GMAIL_FETCH_EMAILS), as its guide and a search give it: catalog
	// {grant, tool} finds it by either, and tools takes either.
	Slug        string          `json:"slug,omitempty"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
	ReadOnly    bool            `json:"read_only,omitempty"`
	// Returns are the paths of the ids, links and lists its answer gives back
	// (data.messages, data.spreadsheetId), as planque reads them from the
	// vendor's description: where a check's items are, and what a taf keeps.
	Returns []string `json:"returns,omitempty"`
	// RunsWith are the arguments the tool runs with, asking nobody, where
	// another it takes is what it's held for: KIFF's word.
	RunsWith []string `json:"runs_with,omitempty"`
	// Shortened: the description was cut, or the arguments left out to
	// keep the catalog bounded; catalog {grant, tool} shows it in full.
	Shortened bool `json:"shortened,omitempty"`
}

// bound keeps the catalog under MaxCatalog: each description is cut, and
// the arguments go to the tools they fit, in the vendor's order. Past
// that, descriptions are cut shorter, then the last tools keep their name
// alone. Every tool keeps its name, so the model can ask for any of them in
// full; only names past MaxCatalog themselves are left out. It answers the
// tools, how many of them are shortened, and how many are left out.
func bound(tools []catalogTool, room int) ([]catalogTool, int, int) {
	shorten := func(from, limit int) {
		for i := from; i < len(tools); i++ {
			if r := []rune(tools[i].Description); len(r) > limit {
				tools[i].Description, tools[i].Shortened = string(r[:limit])+"…", true
			}
		}
	}
	size := func(t catalogTool) int {
		if t.InputSchema != nil {
			t.Shortened = true // reserve the marker if its arguments don't fit
		}
		t.InputSchema = nil
		b, _ := json.Marshal(t)
		return len(b) + 1
	}
	base := func() int {
		n := 0
		for _, t := range tools {
			n += size(t)
		}
		return n
	}
	shorten(0, MaxDescription)
	if base() > room {
		shorten(0, 200)
	}
	// The last tools lose their description and returns, one at a
	// time, before any loses its name (or its slug, which finds it too).
	used := base()
	for i := len(tools) - 1; i >= 0 && used > room; i-- {
		if tools[i].Description != "" || tools[i].Returns != nil {
			before := size(tools[i])
			tools[i].Description, tools[i].Returns, tools[i].Shortened = "", nil, true
			used += size(tools[i]) - before
		}
	}
	left := 0
	for used > room && len(tools) > 1 {
		used -= size(tools[len(tools)-1])
		tools, left = tools[:len(tools)-1], left+1
	}
	free := room - used
	for i := range tools {
		full, _ := json.Marshal(tools[i])
		if n := len(full) + 1 - size(tools[i]); n <= free {
			free -= n
		} else if tools[i].InputSchema != nil {
			tools[i].InputSchema, tools[i].Shortened = nil, true
		}
	}
	shortened := 0
	for _, t := range tools {
		if t.Shortened {
			shortened++
		}
	}
	return tools, shortened, left
}

// catalogNote says how complete a bounded catalog is, in the words the
// model acts on: what is listed, and how to read a shortened tool whole.
func catalogNote(listed, shortened, left int, truncated bool) string {
	switch {
	case left > 0 || truncated:
		return fmt.Sprintf("%d tools are listed; the vendor has more that didn't fit. %d listed tools are shortened: catalog {grant, tool} shows one in full.", listed, shortened)
	case shortened > 0:
		return fmt.Sprintf("Every tool is listed (%d). %d are shortened, with arguments or description left out: catalog {grant, tool} shows one in full.", listed, shortened)
	default:
		return ""
	}
}

func deref(r *tool.Result) tool.Result {
	if r == nil {
		return tool.Result{}
	}
	return *r
}

// answered is planque's refusal as the model reads it: the status and planque's words.
const answered = "planque answered %d: %s"

// do calls planque with the agent's key. A refusal comes back as a result
// the model can read; err is for planque not answering.
func (t *Tool) do(ctx context.Context, method, path string, body []byte) ([]byte, *tool.Result, error) {
	return t.doBounded(ctx, method, path, body, 1<<20)
}

func (t *Tool) doBounded(ctx context.Context, method, path string, body []byte, limit int64) ([]byte, *tool.Result, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.base+path, rd)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("planque: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, fmt.Errorf("planque: reading answer: %w", err)
	}
	if int64(len(raw)) > limit {
		return nil, nil, fmt.Errorf("planque: answer exceeds %d bytes", limit)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Error == "" {
			e.Error = http.StatusText(resp.StatusCode)
		}
		r := &tool.Result{Text: fmt.Sprintf(answered, resp.StatusCode, e.Error), IsError: true, Asked: true}
		// planque's own code for the refusal, which it sets only itself:
		// passed on in a code's shape, or not at all.
		if tool.IsCode(e.Code) {
			r.Code = e.Code
		}
		return nil, r, nil
	}
	return raw, nil, nil
}

// sessionShape is a chat's id as planque takes it on a request (its
// askedInOK): 1 to 128 letters, digits, - or _.
var sessionShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// withSession puts on a new grant's request the chat that asks for it: the
// runner's session (run.RefFrom), never anything from the model's input, so
// a chat's delete can end what it asked for that no taf uses (planque keeps
// it beside the grant, never in the request the owner signs). With no run,
// or a session planque wouldn't take, nothing is added and the request is as
// before.
func withSession(ctx context.Context, ask map[string]any) map[string]any {
	if ref, ok := run.RefFrom(ctx); ok && sessionShape.MatchString(ref.Session) {
		ask["session"] = ref.Session
	}
	return ask
}

// forWhom adds to a request for a connection the person whose run it is, as the runner names them, never anything from the
// model's input: planque answers with what they have connected themselves, and with nobody else's. A run that isn't a member's
// adds nobody.
func forWhom(ctx context.Context, ask map[string]any) map[string]any {
	if q, ok := run.RequesterFrom(ctx); ok && q.Kind == run.ByMember && q.ID != "" {
		ask["person"] = q.ID
	}
	return ask
}
