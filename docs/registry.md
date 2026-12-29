# The registry

An agent is stored here, not written as code: a definition per tenant, built
afresh for each request with its own KIFF key. The key is never stored with
the definition; the definition names it, and `Secrets` looks it up within
the tenant.

Packages: `registry` (the definition, `Build`, the ports `Agents` and
`Secrets`), `registry/secretsmanager` (`Secrets` on AWS Secrets Manager),
`store/memory` and `store/dynamodb` (`Agents`).

## A definition, as stored

`PUT /agents/rae` for tenant `t1` stores this (JSON; `keep` shortened to two
of its eight kinds):

```json
{
  "tenant": "t1",
  "id": "rae",
  "instructions": "You refund orders. Every write goes through KIFF.",
  "model": "claude-opus-5-5",
  "price": { "Input": 4000000, "Output": 20000000, "CacheRead": 200000, "CacheWrite": 5000000 },
  "max_tokens": 8192,
  "effort": "high",
  "gateway": "https://mcp.kiff.dev/mcp",
  "key_ref": "kiff/rae",
  "keep": {
    "owner_message": { "Keep": 2, "Retention": 2592000000000000 },
    "tool_result": { "Keep": 1, "Retention": 0 }
  },
  "max_cost_micro_usd": 500000,
  "history": 20,
  "history_tokens": 30000
}
```

- `history_tokens` bounds what the earlier runs' messages take (estimated, four
  bytes a token). In a chat, what no longer fits is summarised, not dropped.
- `max_tool_result_bytes` bounds what one tool result puts in the model's
  context, after a result that is wholly JSON is compacted: 0 or left out is
  32 KB, up to 256 KB. A longer result is cut with a note to call again with a
  filter or a smaller limit. A list from an app is shortened by whole records:
  its fields with nothing in them go, what every record that came has the same
  is said once, below the list, and then come the first records that fit, with
  how many were left out and where to go on (`agent/records.go`). A list that an app answers has how many records
  came beside it, counted by the engine in a field of its own
  (`"messages (counted)": 17`); whether the app has more is in the app's own
  fields, as they came. The turn that reads a result writes all of it to
  the cache, so a broad search paging through long answers costs more each
  turn than the thread does.
- `keep.kept_read`, `{ "Keep": 3, "Retention": <idle>, "Max": <at most> }`
  (`UntilIdle`), keeps what a chat read for its next messages, sealed. Left
  out, nothing is kept.
- `keep.call_trace`, `{ "Keep": 2, "Retention": <how long> }` (`Kept`), keeps a
  trace of each tool call for after the run, scrubbed by `trace`:
  `{ "whole": [<tool>…], "inputs": [<tool>…] }`. A tool in `whole` keeps its
  input and result as they were, one in `inputs` its input and its result's
  size; any other keeps its input's field names and its result's size. A
  failure of a tool in `whole` or `inputs` keeps its words' start (512 bytes);
  any other's keeps only that it failed, never its words. An input argument the tool's schema marks
  write-only stays hidden. Whatever is kept is masked first (`scrub`, the
  replays' own shapes): an address, a phone or card number, an IBAN, a uuid or
  a token-shaped string becomes a fixture value, field names included. Name in `whole` and `inputs` only tools whose content is the agent's own, never a read of a company's data: a vendor's tool (its gateway name is its vendor's) keeps its field names only whatever the trace lists, checked each call, since KIFF's gateway adds those tools mid-conversation. Left out, nothing is kept,
  whatever `trace` says; `UntilEnd` is refused, and so is a `Retention` of 0 (for good) or past 30 days (`session.MaxTraceRetention`). A replay reads a trace once its
  call has expired (`coachreplay`, `Call.Partial`). A held call is traced at
  its hold, then again with its result when its run goes on, and a replay reads
  that result in its place; a card's answer is the person's own and isn't traced.
- Kinds a `keep` leaves out take another kind's rule (`session.Defaulted`):
  `component`, `trial_write`, `call_ref`, `summary`, `called`, `answered`,
  `own_refused` and `worked_out` are kept like `agent_message`. `worked_out` is
  what `work_out` added up: each amount and currency as the agent gave it, and
  the answer, without what each figure is of. `own_refused` is a call to the
  agent's own tool (a card, a note) that the tool refused, with the start of
  its input (512 bytes, which can hold the owner's words, as a card does) and
  the tool's reason. Where a service outside the agent answered no (planque, to
  a connection), the chat's later messages read it, as they read a `called`.
- An `agent_message` written in a turn that also called tools says so,
  `before_calls: true`: a note of the agent's as it works, not a message to
  its person. The calls themselves are gone once the run ends.

- `price` is per million tokens, in millionths of a dollar. With both cache
  prices set, every turn uses the prompt cache; without them it doesn't, so
  the cost cap never counts cache tokens as free (#77). `CacheWrite` is the
  5-minute write price (1.25× input on Claude).
- `speed` (optional): `"fast"` runs the turns at the provider's fast output
  when someone waits on the run (an owner's message, a trial, an eval), never
  for a schedule or an event. `price_fast` is what those turns cost, and
  counts the cache as `price` does, so the cost cap counts them at their
  price. A conversation keeps the speed it began with, since the cache is per
  speed. A fast turn that the provider turns away for its fast limits or its
  load runs at once at standard speed, and the conversation stays at
  standard. Each turn's `usage` event records its `speed`.
- `thinking` (optional): `"summarized"` asks the model for a summary of its
  thinking as it writes it, streamed to whoever follows the run as `thinking`
  events, so someone waiting sees what it considers. `"updates"` keeps the
  reasoning hidden and streams only the short progress notes the model writes
  between tool calls ("Checking your last refunds…"), each whole, as an
  `update` event, under the API's beta `thinking-display-updates-2026-08-18`.
  On these models a line written before a tool call comes back as such a note,
  not as text: under `"summarized"` it is mixed with the reasoning's summary,
  and with no `thinking` it is hidden. Nothing records the events. Empty keeps
  the thinking hidden, the provider's default. The thinking is billed the same
  either way: it's taken only for a model that thinks whether asked or not
  (`registry.ThinkingModels`: Claude Opus 5.5, Sonnet 5.5, Fable 5 and Mythos
  5), since on another it would turn thinking on or be refused; `"updates"`
  only for one that writes progress notes (`registry.UpdatesModels`: not
  Mythos 5).
- `defer_vendor_tools` (optional): every gateway tool that isn't KIFF's own
  (`kiff_*`) goes to the model deferred, whatever its name. A Card that
  covers a vendor's tools mid-conversation (Setup's reads) then leaves the
  cached prefix as it was, instead of starting the cache over.
- `own_words` (optional) and `own_words_by`: what the taf's person wrote
  themselves while the version was set up, each `{said}` (a message they
  typed) or `{asked, answered}` (a question and the answer they picked), at
  most 200 and 8,000 bytes in all, and the KIFF subject of that person,
  required with them. A value a browser act types counts as theirs when it's
  whole in what they said or answered, never in a question asked of them, in
  their own runs and the runs nobody asked for (its schedule); never in
  another member's run of a shared taf, nor a door's, a manager's or an
  agent's. It changes whose word a value is, never where it may go: the Card
  decides that. An unknown field is refused, so a sender waits for the
  engine that reads these.
- `disclose` (optional): `{line, lines?, in: [{tool, fields, fallback?}]}`. The runtime
  puts `line` ("Written by an AI agent for the company.") in each call of a
  named tool, a tool KIFF names with a connection's part before or after it
  too, and a gateway tool whose name at its vendor, as KIFF's gateway lists
  it (`dev.kiff/vendor_tool`), is exactly a named tool, whatever its
  connection is called (a door bot's `SLACKBOT_SEND_MESSAGE` under
  `connector_…_k3f9` or a name Setup chose), so a message to someone outside the company says an AI agent wrote it,
  and for whom, whatever the model wrote (Eval 42193895936; AI Act Art.
  50(1)).
  - **It goes first, in each part:** at the top of each of `fields` (dotted
    paths, a list's with `[]`, such as `content[].value`: each of its items) the call carries words in. One sent empty beside words stays empty, so the line
    never stands in for a mail's subject and what a card shows is what goes; with every one of them empty it goes in one.
    A call that carries none of them gets it as the first field the tool takes, when it carries that one's parent. That last only when
    the tool's own input schema has that field or takes words elsewhere: a
    payment that takes an amount alone carries no line, and a field a tool
    doesn't take is refused by KIFF. `fallback` (dotted paths, such as a
    mail's `subject`) takes it only when the call carries none of `fields` and
    no parent for the first: then each fallback the call carries as text starts
    with the line and a space, since a subject is one line. With a body there,
    the line never goes in the fallback, so a reply's subject keeps "Re:" first. Several fields can be renderings of
    one message (an email's `text` and its `html`) and a reader is shown one
    of them, so each starts with the line. Whoever reads the message reads it
    before anything else, as the Commission's guidelines show the label.
  - **In the message's language:** `lines` is the same sentence in other
    languages, by two-letter code (`{"es": "Escrito por un agente de IA para
    la empresa."}`; `zh` is Traditional Chinese and `sr` is Serbian in either
    script), at most 48. The line that goes first is the one in the language
    the message is written in, told from all its fields read together (html
    tags left out) by every language the apps speak: a script one language
    owns says it by itself (Hangul is Korean, kana Japanese, Thai, Greek,
    Hebrew, Georgian, Armenian, Bengali, Khmer and Lao likewise, Han alone
    Chinese), and a script several share (Latin, Cyrillic, Arabic, Devanagari)
    by the common words of its languages: at least two, and more than any
    other's. So Urdu is never taken for Arabic, nor Hindi for Nepali, and a
    text of mixed scripts, with too few words or with two languages tied, gets
    `line`. Otherwise, `line`. Every field gets the same one.
  - **Said once, wherever the model put it:** each of the lines, in any
    language and as html writes it (`&amp;` for `&`), is taken out of each
    field wherever it is, with the space around it, before the right one goes
    first. The rest of the text is as the model wrote it. A call that already
    reads that way is sent as it was, so a second pass changes nothing. One
    that carries none of the fields is sent as it was.
  - **In an html part** (a field whose name says html, such as `html` or
    `body_html`, or whose text is a whole page), the line is a paragraph of its
    own, escaped (`<p>Written by an AI agent for Smith &amp; Co.</p>`), so it
    never runs into the first sentence. It goes just inside the page's
    `<body>` when there is one, and never before its doctype.
  - **A quote of an earlier message keeps its line:** on lines that start with
    `>`, or inside an html `<blockquote>`, the earlier message is as it was
    sent.
  - What the call sends, its record and a hold's stored input carry the line;
    the model's own turn goes back to it as it wrote it.
  - **What the model is told after such a call** (`agent.TookIt`): that the app took it, and that this doesn't say whether
    a message arrived, so the agent says "sent" and never "it's in your inbox" until something read it there. It's added
    to the model's words alone, after the answer, for each named tool and whichever way the answer came: at once, after
    a yes, or by a run that was started again. The run's record keeps the app's answer as it was, and an app's own later
    word on the message is told without it. Test: `TestASendIsToldAsTakenAndNotAsArrived`.
- `show_types` (optional, with `show`): the cards the agent shows instead
  of Coach's set, from a taf's own: `ask_coach`, a line and an Ask Coach
  button that opens Coach on the taf with the owner's request written in.
  A taf shows it for a setting only Coach changes (a connection or its key,
  its Card, tools or schedule). It waits for nothing. And `ask_owner`, the
  taf's question for the person its run acts for, when only they can give
  what it needs (a word, a choice, a missing value): its text and up to four
  options. Words that only describe the work (a title, a note) are no
  such thing: the taf writes them from the request, or leaves them out where
  the tool lets it, and says in its answer when something it was asked to
  write there is missing. How much, to whom and which one it never guesses:
  it asks, and an agent without `ask_owner` stops there and says what's
  missing. The run waits on it for 24 hours (`run.ReplyWait`) and goes on
  with the answer as the person's own message, never as the call's result.
  A choice or a reply typed in its session is its answer: the call's result
  says it was answered (`agent.Replied`), never set aside as a card written
  over is, and the chat's history records it answered (`agent.RepliedLine`).
  Unanswered by then, the run stops, CANCELLED, saying it stopped waiting,
  and collects nothing it waited on beside it. It's never an approval.
- `wording` (optional): claims the agent may make only once its run did them, as data:
  `[{patterns, unless_done, instead?, fix}]`. A message that says one ("I've noted it") with none of the calls
  `unless_done` names (`memory:write`) gone through in the same run goes back to the agent with `fix`, twice at most;
  then its sentence is said as `instead`. Each pattern is RE2, matched without case on whole words (`show.Claim`). At
  most 32 rules of 32 patterns. A rule with no `unless_done` is a list of phrases and no more: it's read and left
  aside, since no list of words decides what a person is shown.
- `credit` (optional): `{line, after, in: [{tool, fields}]}`, checked as
  `disclose` is and kept, and **never put in a call**. Since 7 Nov no message
  carries a credit line ("Built with tafs."), on WhatsApp, SMS or email: the
  owner's call. A definition that still names one saves as before.
- `tenant` and `id` come from the verified caller and the path; a body that
  says otherwise is refused.
- `gateway` must be on the server's own list (`Server.Gateways`), so a
  definition can't send its key anywhere else.
- `key_ref` names the key; it is never the key.
- `workspace` (optional, off by default) gives each run a workspace: files
  and commands, with no credentials and no way out (#86). Only an agent that
  needs one sets it, such as kiff/tafs' setup agent.
- `files` (optional, off by default) gives each run the `deliver_file` tool:
  a file the run made, kept 30 days for everyone on the account
  ([runs.md](runs.md#files-a-run-delivers)).
- `keep` has a rule for every event kind (`session.DefaultPolicy` gives one).
  `Retention` is in nanoseconds: 30 days here.
- `Check` refuses what can't run safely: a bad ID, no cost cap, a gateway
  that isn't https, a keep policy missing a kind, more than `MaxSize` bytes
  as stored.

`DELETE /agents/rae` removes its schedules, runs, sessions and notes, then
the definition, so a retry after a failure carries on.

## Building an agent

```go
b := &registry.Builder{
	Agents:   agents,
	Secrets:  secretsmanager.New(sm.NewFromConfig(cfg), "agents/"),
	Model:    anthropic.New(),
	Gateways: []string{kiff.URL},
	Connect: func(ctx context.Context, tenant, agent, gateway, key string) ([]tool.Tool, error) {
		return warm.Tools(ctx, gateway, tenant, agent, key) // warm := &kiff.Sessions{}
	},
}
a, def, err := b.Build(ctx, "t1", "rae")
```

`Build`, once per request:

1. reads t1's definition of `rae`, and refuses a record of another tenant or
   ID;
2. refuses a gateway not on `Gateways`, **before** looking up any key;
3. looks up the key with `Secrets.Key(ctx, "t1", "kiff/rae")`;
4. lists the gateway's tools with that key, so a run sees what its Cards
   reach today. `kiff.Sessions` keeps the gateway session (its handshake) for
   the agent's next run, for at most two minutes, per gateway, tenant, agent
   and key, and never across any of them: a new key replaces it, and any
   refusal or failure drops it. The tools are still listed each run, so a Card
   that changed shows at once;
5. adds the run's workspace tool when the definition asks for one; `BuildRun`
   names the run, and without a run or a server `Workspace` it refuses
   (`ErrNoWorkspace`) rather than build the agent without it;
6. adds the run's `deliver_file` tool when the definition asks for files and
   a run is named. A build for no run (a check's probe) goes without it, and a
   run on a server with no files is refused (`ErrNoFiles`);
   then the run's `result` tool, when the server's `Result` gives one: none
   for a run a person's chat or a door started, for a build with no run, or
   for an agent that drafts tafs (Coach);
7. returns the agent, checked, and the definition (its keep rules and history
   size are the runner's to apply).

## Keys on Secrets Manager

A key is the secret named prefix + tenant + `/` + its reference:

| Prefix | Tenant | `key_ref` | Secret |
|---|---|---|---|
| `agents/` | `t1` | `kiff/rae` | `agents/t1/kiff/rae` |
| `agents/` | `t2` | `kiff/rae` | `agents/t2/kiff/rae` |

```go
secrets := secretsmanager.New(client, "agents/")
key, err := secrets.Key(ctx, "t1", "kiff/rae") // the string in agents/t1/kiff/rae
```

- **A reference stays in its tenant.** The tenant is one name segment and the
  reference a path of them, each of letters, digits and `_+=.@-`, none empty,
  `.` or `..`. The name always starts with the tenant's own segment, so
  `../t1/kiff/rae` from t2 is refused, and so is a tenant `t1/kiff`. Nothing
  refused reaches Secrets Manager.
- **Only the secret asked for is a key.** Secrets Manager may read a name
  ending in `-` and six characters as part of an ARN and answer with another
  secret; an answer under another name is `secretsmanager.ErrNotFound`.
- **A missing secret** is `secretsmanager.ErrNotFound`. An empty or binary
  secret is refused. The secret's string is the key, spaces trimmed.

To give t1's agent `rae` its key, store the KIFF agent key as a plain string
secret named `<prefix>t1/kiff/rae`, and give the function's role
`secretsmanager:GetSecretValue` on secrets under the prefix only. The prefix
is configuration; it is never a constant in code.

Runnable: [`registry/secretsmanager/example_test.go`](../registry/secretsmanager/example_test.go).
