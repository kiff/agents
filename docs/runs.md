# Runs

A run is one execution of an agent: one owner message, or one scheduled or
triggered job. It keeps one ID and one status for its whole life, through any
number of pauses. A session is the thread of runs it belongs to.

Packages: `run` (the type, its moves, the store port), `runner` (start and
execute), `chat` (a conversation), `agent` (the loop).

## A run, as stored

A run KIFF holds a call of, as `Runs.Get` returns it (JSON):

```json
{
  "id": "5c4c1b44224543331c22207410d6bc18",
  "tenant": "t1",
  "agent": "rae",
  "session": "ff4be946685b1e5b376c6966ed4d77b3",
  "trigger": "owner",
  "status": "PAUSED",
  "input": "Refund order 42.",
  "stop": "paused",
  "output": "The refund of order 42 waits for your answer.",
  "cost_micro_usd": 0,
  "turns": 2,
  "requirements": [
    {
      "call_id": "toolu_01",
      "tool": "stripe_refund",
      "input": { "order": 42, "amount": 90000 },
      "operation": "op-refund-42",
      "exception": "exc_123",
      "expires": "2026-10-16T09:10:00Z",
      "answered": "2026-10-16T09:03:12Z",
      "answer": "approved"
    }
  ],
  "paused": {
    "reply": {
      "role": "assistant",
      "blocks": [
        { "kind": "tool_use", "call_id": "toolu_01", "tool": "stripe_refund",
          "input": { "order": 42, "amount": 90000 } }
      ]
    }
  },
  "created": "2026-10-15T23:13:49.935718Z",
  "updated": "2026-10-15T23:13:49.936651Z",
  "version": 3
}
```

- `requirements`: one per call KIFF holds, from the gateway's result `_meta`
  (`dev.kiff/call`):
  - `operation`: the call's `kiff_operation_id`. Repeating the identical call
    with it collects the outcome.
  - `exception`: KIFF's ID for the owner's decision. Its `hold_answered` alert
    names it, and withdrawing the call takes it.
  - `expires`: when the hold stops waiting; expiry means refused. A
    requirement with no expiry resolves only when answered.
  - `answered`, `answer`: when and what KIFF answered (approved, refused,
    expired, invalidated), from its `hold_answered` alert (`run.Answer`). KIFF
    makes one question of two equal calls, so two requirements may name the
    same exception: one answer is recorded on both.
- `paused`: the turn the run paused in (the model's message, and the results of
  the calls KIFF didn't hold). The API never shows it; it exists to continue.
- `done` (#249): the calls that acted and went through, over all the run's
  parts, in order: each one's `call_id`, `tool` and `input`, with `resource` and
  `invocation` when KIFF named them. Only a Write call that doesn't only read
  counts, and only once KIFF allowed it and the vendor didn't fail. A call
  refused unmade, held, refused or made in a trial doesn't. It comes from the
  calls' results, never the model's words. A run that fails after a refund went
  through still lists the refund, so whoever shows the failure can say what was
  done. Stored at each pause and at the end, and shown by the API. The inputs
  together stay within `MaxDoneBytes` (64 KB), so the run fits its store item.
  Past that, a call is still listed, without its `input`.
- `sent`: how many of the run's calls that act may have reached the vendor:
  those in `done`, and those whose outcome isn't known (KIFF sent one and lost
  the answer, or its result never came back), never one KIFF or its
  connection refused before sending. Counted from KIFF's word on each call. Shown by the API, always, 0 included: 0 means nothing the run did can
  have changed anything; more than `done` lists means something may have,
  though no result said so.
- `tally`: the run's count of its calls, by tool, from their record: `sent`,
  `held`, `refused`, `failed` and `unknown` (sent, with no word on whether it
  took effect), each left out at 0. It covers the calls that act and those
  KIFF refused, reads included. A caller shows it beside the run's words, so
  the count the owner reads is the record's, never the model's. Absent for a
  run that counted nothing, and for one that ended before it was kept.
- `source`: set when a schedule or an event started the run (the schedule's ID).
- `ended`: when the run moved to a final status, kept however it's written after.
- `erased`: its person deleted the thread it ran in (`DELETE /sessions/{id}`). What was written in it is gone:
  `input`, `said`, `aside`, `deliver_to`, the files sent with it, `output`, `error`, the text of what was written while it went, the
  calls' inputs and results (`withheld`'s included), and its turns. What stays is the record that it ran and what it cost: ids, status,
  times, turns, tokens, cost and meter, the tools called with KIFF's ids for them, how each held call was answered,
  and `stop` and `refusal`, which are categories, never words. A thread whose run hasn't ended can't be deleted
  (409 `run_going`).
- `refused`, `declined`: how many of its calls KIFF refused outright (outside the
  Card), and how many it held that the owner then refused, over all its parts.
- `usage_tries`, `usage_retry`: its usage report KIFF hasn't taken yet
  ([What a run reports to KIFF](#what-a-run-reports-to-kiff)).
- `version`: every change is a compare-and-set on it.

## What a run reports to KIFF

Every run that ends having used AI (`cost_micro_usd` above 0) is reported to KIFF once,
with its agent's own key: `PUT /v1/me/runs/{run}/usage` (`kiff.UsageOf`). KIFF keeps one
row per run and works out its credits from it, so a run's usage outlives the run, which its
agent's keep rules may delete. A run that used no AI, such as one refused before its first
turn, isn't reported.

```json
{
  "agent": "rae",
  "session": "ff4be946685b1e5b376c6966ed4d77b3",
  "trigger": "schedule",
  "source": "sch_7Kq2",
  "requester": { "kind": "member", "id": "user_01" },
  "started": "2026-11-07T08:00:00Z",
  "ended": "2026-11-07T08:00:41Z",
  "cost_micro_usd": 30000,
  "turns": 4,
  "status": "COMPLETED",
  "stop": "answered",
  "failed": false,
  "refused": 1,
  "kept_until": "2026-11-14T08:00:41Z"
}
```

- **Only what the run recorded,** never anything the model said: what started it and who
  asked, when it began and ended, what its turns cost, and how it ended.
- **`failed`** is an `ERROR`: the run failed on our side (it couldn't start, or its invocation,
  kiff/agents or the model failed it). A cap, a cancel or a refusal isn't a failure.
- **`refused` and `declined`** don't change what the run cost: they say what was blocked.
- **A crash isn't paid twice.** A turn of an invocation that stopped before it stored what it
  cost isn't in `cost_micro_usd`, so a run carried on after it counts what it stored.
- **`kept_until`** is when kiff/agents may delete the run (absent: kept until deleted). Until
  then, whoever shows the report can open the run.

**Sent from the store** (`run.Reporting`), on the write that moves the run to a final status,
whichever path makes it: the run itself, a cancel or the sweep. A report KIFF doesn't take
(no 2xx within 5 s) never fails the write. It's kept on the run (`usage_tries`,
`usage_retry`), and the sweep sends it again after 5 min, 20 min and 1 h (`run.UsageWaits`),
then gives it up and logs it. Once KIFF doesn't take one in a sweep, that sweep sends no other,
and the rest wait for its next look, so a sweep never spends its time on a KIFF that's down. KIFF
keeps a run's first report, so one sent twice changes nothing. A run whose agent was removed can't be reported, since its key went with it.

## Where a run's turns run

Every turn goes to the Claude API, with KIFF's key, unless the function is
configured otherwise. **The Bedrock backup is off by default**, and only these
settings turn it on:

| Setting | What it does |
|---|---|
| `AGENTS_MODEL_SOURCE` | `anthropic` (the default) or `bedrock`: where new runs go |
| `AGENTS_BEDROCK_FALLBACK` | `on`: a new run whose first turn the Claude API refuses for credits, or can't serve once its retries are spent, goes to Bedrock |
| `AGENTS_BEDROCK_DAILY_USD` | the most Bedrock's turns may cost in a UTC day; **without it, Bedrock refuses every turn** |
| `AGENTS_BEDROCK_ACCOUNT_DAILY_USD` | each account's share of that day; without it, a tenth of the cap. A paying plan's share is never below it and grows with what the plan can pay for |
| `AGENTS_BEDROCK_UNBOUNDED_DAILY_USD` | an unbounded account's share (an agreement, or internal); without it, two fifths of the cap |
| `AGENTS_BEDROCK_RESERVED_TENANTS` | the accounts (tenant ids, comma-separated) the reserved slice is for: the store reviewers'. They have no share of their own. Set on purpose, empty by default, never taken from another list |
| `AGENTS_BEDROCK_RESERVED_USD` | the slice of the cap only those accounts may spend; without it, a fifth of the cap once any are listed |
| `AGENTS_BEDROCK_TENANT_CAPS` | some accounts' own shares, whatever their plan: `tenant=usd` pairs, comma-separated. The test pilot's account (internal, so unbounded by its plan) is held to a fixed amount a day this way. Each within the cap less the reserved slice; set on purpose, empty by default |

- **The words follow a switch, the same day.** Changing `AGENTS_MODEL_SOURCE` changes
  which company gets people's data, so these move with it:
  - kiff.dev/subprocessors and the DPA mark the provider in use ("In use now"), in one
    reviewed kiff/cloud PR merged with the switch;
  - the App Review notes' "(now …)" (kiff/tafs `docs/review-notes.md`, and the App Store
    Connect and Play notes, saved only once approved);
  - the record of processing and the DPIA.
  The AI consent's "Right now" line follows by itself (kiff/tafs#2085): tafs cloud reads
  `GET /ai/source` and shows no line when it can't, or when a run may go to a fallback.
  Each instance keeps a good read for 5 minutes, so after a switch, wait about 5 minutes
  (or redeploy tafs cloud) before checking the consent screen. No consent version changes
  for a provider already listed.
- **Bedrock** is Claude in Amazon Bedrock, in our own AWS account: bedrock-runtime,
  from the function's region, through the EU inference profiles
  (`eu.anthropic.claude-sonnet-5-5`, `eu.anthropic.claude-opus-5-5`), signed with
  the function's own role. `infra/aws.sh` grants exactly that, with
  `AGENTS_BEDROCK=on` (the document is `infra/bedrock-policy.sh`'s). A rerun of
  `infra/aws.sh` keeps all eight settings above as the function has them, the
  share and the reviewers' slice included; one given is set, and an empty one
  removes it. `infra`'s test checks that every setting the function reads is
  kept, since one dropped by a rerun falls back to its default, a different limit.
- **A run stays where it started.** Only a new run's first turn falls back, and
  only before anything of it streamed. A run under way that the Claude API
  refuses fails with its reason, as it would without a backup. That holds for a
  run the sweep carries on after its invocation crashed too: where its turns ran
  is stored with each turn that acts, before its calls go out. A run the sweep
  restarts from its start (it crashed before any turn acted or paused) sends none of its
  earlier turns, so its next turn is a new run's first.
- **What falls back:** the credit refusal (400 `invalid_request_error`, "credit
  balance"), or 500, 502, 503, 504 or 529 once the SDK's retries are spent.
  **Never** any other 400, a context too long, a refused key (401, 403), or a
  rate limit (429).
- **The daily cap:** Bedrock's turns count against a day's total, kept in the
  usage table, at Bedrock's price (Anthropic's list ×1.1 for the EU profiles).
  Past the cap, or with none set, a turn that would go there fails with
  its own words, alongside the Claude API's.
  - **It holds however many turns start at once.** Before a turn runs, its worst
    case is reserved against the cap in one conditional write (`model.WorstCase`:
    its text counted a token a byte at the dearest input price, a PDF eight
    tokens a byte with a 10,000-token floor, an image at least 4,800, the API's
    tool instructions, and all of its `MaxTokens` as output, at Bedrock's price,
    never more input than the model's context window). A turn whose worst case
    doesn't fit is refused before it runs. Once it's done, the day is settled
    to what the turn cost; a turn that fails gives its reservation back.
  - **So the cap is reached early, never passed:** a day's last turns can be
    refused while reservations are out, though what they'd have cost fits.
  - **A settle that fails** leaves the worst case counted, the safe side, and
    never fails the turn: the turn's real cost is below its worst case. A turn
    that cost more than it is logged, a bound that broke.
  - **A run already on Bedrock** whose next turn doesn't fit fails there,
    mid-way, with that reason: it doesn't move to the Claude API.
- **What Bedrock doesn't serve:** fast output and Anthropic's web search and
  fetch (a turn there runs without them), and the Models API (the context
  window comes from a fixed table). A fallback turn starts a fresh prompt cache.
- **Where turns go, for the AI consent:** `GET /ai/source` answers what new
  runs' turns go to, from this configuration, so the apps' consent names the
  company from the one place that decides it:
  `{"source": "bedrock", "geo": "eu"}`, `{"source": "anthropic"}`, or
  `{"source": "anthropic", "fallback": "bedrock"}` when a run may go to either.
  Unset, it answers 503, and the apps show no line rather than a guess.
- **The record:** a run stores `model_source` and `model_region` (the caller's
  region; Bedrock doesn't say where in the EU it ran), and each turn's usage
  carries `source` and `region`. A model that runs in one place names none.
  A run from before this, with turns or a turn it acted in, goes on on the
  Claude API. A new run's summary of an earlier conversation that no longer
  fits is a turn of its own, before the run's first: it can fall back on its
  own, and its usage event, not the run, says where it ran.
- **Errors** from Bedrock have AWS credentials (key ids, session tokens, SigV4
  signatures) taken out of their text before they're logged.
- **The day's cap** (`AGENTS_BEDROCK_DAILY_USD`) is shared by every account:
  past it, Bedrock refuses every turn until 00:00 UTC. So that no one account
  can spend it for everyone (a loop, a scripted account, a heavy test):
  - **Each account has its own share of the day**, sized by its plan as KIFF
    says it when a run starts (the allowance's `ai`: the plan's kind, and
    `period_micro_usd`, the most its period's balance and Coach's fair use can
    pay for). Past it, that account's turns are refused and the others' still
    run. KIFF's balance stays what stops a run for credits; the share only
    bounds a run away (a loop, a failed run, which is free), and never stops a
    paying account that has credits left:
    - **No plan:** the flat share. What bounds it is KIFF, whichever model
      runs it: KIFF holds what each such run may cost, and stops them at a
      day's ceiling, with `making_paused`.
    - **Solo and Team:** what the period can pay for, a tenth more and $20
      (`model.ShareHeadroomMicroUSD`: twenty Coach turns' worst cases in
      flight as the balance ends), and never below the flat share
      (`AGENTS_BEDROCK_ACCOUNT_DAILY_USD`). There is no other ceiling: they
      spend only what they paid for.
    - **Unbounded** (an agreement, or internal): two fifths of the cap
      (`AGENTS_BEDROCK_UNBOUNDED_DAILY_USD`), since nothing in KIFF bounds it.
      An agreement that needs more says so, and the owner raises it.
    - **Unknown** (a KIFF that doesn't say `ai`, or says a kind not known
      here): the flat share, a tenth of the cap by default.
    - The run keeps the plan said at its start (`run.Run.Plan`), so all its
      turns, a resumed run's included, are sized by it. The allowance's
      minute-long keep keeps the plan too: a pack bought now sizes the runs
      that start a minute later.
    - No share passes what every account but the reviewers' may take of the
      day. So one or two large paying accounts can take most of it, and the
      day's alarms below say so while there's time to raise the cap.
  - **The store reviewers' slice** (`AGENTS_BEDROCK_RESERVED_TENANTS`,
    `AGENTS_BEDROCK_RESERVED_USD`) is inside the cap, not on top: every other
    account's turns stop once the day reaches the cap less the slice, and a
    listed account's go on to the cap itself. A fifth by default, two full
    shares. A listed account has no share of its own, so a reviewer can
    test freely: only the cap itself bounds it.
  - **An account's own share** (`AGENTS_BEDROCK_TENANT_CAPS`) replaces the
    one its plan gives, a reviewer's included. It's for an account nothing
    else bounds: the test pilot's, internal and so unbounded by its plan, is
    held to a fixed amount a day this way. It's still within what every
    account but the reviewers' may take of the day.
  - **Both, or neither.** A turn reserves its worst case on its account's
    share first (in that account's usage, as the period `bedrock|<day>`, so
    erasing the account erases it), then on the day. If the day has no room,
    or its write fails, the share is given back. Each is one conditional
    update, so the day's one item takes plain updates, never a transaction
    that turns starting together would cancel. A give-back that fails leaves
    the share counted, the safe side, and says so in the turn's error.
  - **At 10,000 users:** two conditional writes per Bedrock turn, one on the
    account's item and one on the day's, plus the two settles. The day's
    item is the one every turn writes: at 20 Bedrock turns per user a day,
    that's 200,000 turns, about 2.3 a second on average and some 25 at a
    tenfold peak, so about 50 writes a second against DynamoDB's 1,000 per
    item. Past that, the day's total would be split over several items.

  A run it refuses ends with the limit that stopped it, each with its own code,
  and none of the person's credits used:
  - its account's share of the day spent: `ai_limit_account`
    (`run.AILimitAccount`'s words);
  - the whole day's cap spent: `ai_limit_service` (`run.AILimitService`'s);
  - for both, the run's answer carries `resets_at`, the next midnight UTC after
    it ended (`run.ResetsAt`), when the day's spend starts again. A client
    says it in the person's own time; the stored words name it in UTC, for a
    client that doesn't know the code;
  - Bedrock with no cap set: as a refusal for our balance, `ai_unavailable`
    with `run.AIUnavailable`'s words, on our side, try again later.

  The provider was serving in the first two: only `ai_unavailable` says it
  isn't. The function logs
  *"bedrock: today's spend passed 50% of its cap"* and *"… 80% of its cap"*,
  each once, from the turn that crosses it (reservations count), and *"bedrock: a turn was refused, today's
  cap is spent"* for each turn the cap refuses: a metric filter on each, with
  an alarm, tells the owner before and when it bites. A turn refused for its
  account's share logs *"bedrock: a turn was refused, its account's share of
  today's cap is spent"*, with the account.

## Usage by day

Each run is counted on one usage row per UTC day, provider, agent and source
(`usage.Days`, kept 90 days in the agents table under `DAY|<day>`), as it
pauses and as it ends: its turns, tokens by kind (input, output, cache read,
cache write for 5 minutes and for an hour) and cost since it was last stored,
and at its end the run itself and its credits, in two columns. Both are
KIFF's formula (`usage.Credits`, pinned on KIFF's own examples): KIFF's are
the ones charged, these only measure. `credits_list` is every ended run's;
`credits_charged` leaves out the runs KIFF makes free (`usage.Charged`): a
trial, and a run that ends ERROR. Setup's runs are free in KIFF within its
period's allowance, which only KIFF knows, so they're in `credits_charged`
as charged: on Setup's rows it's at most what was charged. One atomic update
per pause or end. The run keeps its tokens
too (`tokens`, beside `cost_micro_usd`). A day's rows are one query
(`DayRows`): what the owner's Usage view reads, never one read per run.

## Statuses

| From | To | When |
|---|---|---|
| PENDING | RUNNING | claimed |
| PENDING | CANCELLED, ERROR | cancelled, or not claimed within 5 min |
| RUNNING | COMPLETED | answered, a cap stopped it, or the model's turn was refused (`stop` says which; `refusal`, the category) |
| RUNNING | PAUSED | KIFF holds a call |
| RUNNING | ERROR, CANCELLED | failed or lease ran out (`stop` is `context_overflow` when what it had to read outgrew the model's context window, else empty); asked to stop |
| PAUSED | RUNNING | every requirement resolved: claimed again, same ID |
| PAUSED | CANCELLED | cancelled: KIFF's held calls are withdrawn, then the run continues and stops |

COMPLETED, ERROR and CANCELLED are final. `run.CanMove(from, to)` is the table.

## Start and execute

```go
rn := &runner.Runner{Runs: runs, Sessions: sessions, Builder: builder}

r, err := rn.Start(ctx, server.Start{
	Tenant: "t1", Agent: "rae", Trigger: run.ByOwner,
	Input: "Refund order 42.",
})                                      // r.Status == run.Pending

r, err = rn.Execute(ctx, "t1", r.ID, emit) // claims, runs the loop, stores the stop
fmt.Println(r.Status, r.Stop, r.Turns)  // COMPLETED answered 2
```

- No `Session`: `Start` opens one (a chat for `ByOwner`, a job session
  otherwise). With one, the run joins that conversation.
- `emit` gets `agent.Event`s as the run goes (`text`, `thinking` or `update`
  when the definition shows them, `tool_call`, `tool_result`); `nil` in the
  background. A `tool_call` for a gateway tool carries `class`, the tool's
  class as KIFF lists it (`_meta["dev.kiff/class"]`): `read`, `write`,
  `irreversible`, `delete` or `money`. A caller shows from it whether the run
  is reading or acting (a car's call status), never from the model's words.
  The agent's own tools carry none.
- `Execute` leases the run until the caller's deadline plus a minute
  (`runner.MaxRun`, 15 min, if the caller has none). The loop stops 10 s
  before the caller's deadline (`StopTimeout`), to store where the run
  stopped: the recording is ended (or paused) once, then the run is saved,
  retrying a save that fails. If either still fails, the run stays RUNNING
  until its lease runs out, and the next sweep marks it ERROR (or CANCELLED,
  if it was asked to stop), unless it was acting (below).
- **A swept run is logged.** Each run the sweep ends ERROR gets one Warn line,
  `run swept`, with its reason's code (`lease_ran_out`, `never_claimed`,
  `needs_you`, `never_started`, `could_not_continue`, else `other`;
  `run.SweptReason`) and its trigger, and nothing about the account, the taf
  or its input. Nothing else ends those runs, so this line is what the
  stuck-run alarm counts.
- **A run taken up again is logged too.** Each one the sweep carries on gets
  one Info line, `run restarted`, with the step it goes on from (`acting`,
  `pause` or `start`), which restart it is and its trigger, and nothing more.
- **Never twice.** Each gateway call goes with a `kiff_operation_id` of the
  run's own: a hash of the run and the model's call, or of the run and the
  model's own id when it names one (`run.OperationOf`). Before a turn's
  acting calls go out, the run stores the turn (`Acting`), and again with
  their results: its last safe step. A turn that only reads isn't stored.
- A failed run is stored ERROR with a public message (`runner.FailedBuild`,
  `FailedStart`, `FailedRun`, `FailedTime`); the cause is returned, never
  stored.
- **The AI provider refusing our balance** (`model.ErrProviderBalance`: the
  Claude API's 400 "credit balance") stops the run with words of its own,
  `runner.FailedAIUnavailable`: it's on our side, and none of the person's
  credits were used, as KIFF counts a failed run free. The run's `code` is
  `ai_unavailable`, for apps to treat it apart from a credits refusal. The
  log has `model.balance` for it, and none of the API's words. The limit set on our own account (`model.ErrProviderLimit`) stops
  it with the same words.
- **Which refusal it was, in the log.** A turn that the provider refused has a
  code of ours in the run's log line, and never the provider's words:
  `model.balance`, `model.account_limit`, `model.tools_refused`,
  `model.context_overflow`, `model.output_blocked`, or `model.request_refused`
  for anything else in what we sent, which is a fault of ours to mend.
- **A turn that can't go back as it came.** A text with nothing in it, and
  thinking cut off before its signature, are left out of the next request: the
  API refuses the whole request for either. A call that its reply was cut off
  in is given back unmade (`agent.CutOff`), so the model makes it again.
- **Why a call failed, after the run.** A run drops its calls' results when
  it ends, but each call's `Called` line is kept, and a call that wasn't done
  keeps its result's words as its `reason`: on one line, at most 300
  characters, with anything shaped like a credential hidden first (a key's
  known prefix, a Bearer token, a JWT, a run of 24 or more base64 or hex
  characters). Later runs read it on the record line, quoted as the tool's
  answer: data, never what was done. It can still name what the vendor's
  error named, such as a customer, as the result did while the run lived.
- **The count of what a run did.** The runner counts a run's calls that act,
  by tool and by what came of each, from the same outcome each call's
  `Called` line has (`agent.TallyOf`): sent, held, refused (by KIFF or the
  owner, or its hold expired: not sent), failed (a call its connection
  refused with nothing sent, too busy to take it for one, counts here), and
  sent with no word on whether it took effect. After the results of every
  turn that acted, the model reads the count so far (`agent.TallyLine`): "Count so far of this
  run's calls that act, from its record: stripe_refund: 3 sent, 0 held,
  1 refused, 0 failed. Any number you give of calls sent, held, refused or
  failed is one of these, never your own total." Reads aren't counted, nor a
  call refused back unmade (beside a read, or after a refused call:
  ARCHITECTURE.md › Stop after a refused call).
  - **Record totals** (`AGENTS_TOTALS=record`, `runner.Runner.RecordTotals`;
    off unless set, and on in the Eval unless `AGENTS_TOTALS=off`). Asked to
    copy the count, a model still wrote its own ("six submitted" with five sent
    and one held), so with record totals on it gives none: a read KIFF refused
    is counted as refused, and the line becomes `agent.RecordTallyLine`:
    "Count so far of this run's calls that act, and of those KIFF refused, from
    its record: … This count is shown beside your words from the record, so
    never write a number of what was sent, held, refused or failed, whether
    calls or the items they acted on ("six disputes"), nor that none were: say
    what was done and what waits, in words." Its caller shows the run's count
    (`tally`) beside its words; that's why it's a setting, turned on once the
    callers show it. The run's `tally` is kept either way.

  The count is a line after the results, never inside one, so clearing a read result or cutting a kept one can't lose
  it. Across a pause the count is kept with the paused turn
  (`run.Turn.Tally`), without the calls the run waits for: the turn that
  says what it waits for reads them as held (a call whose outcome comes
  later, as sent), and the continued run counts each as it ended. At its end
  the run keeps the whole count (`run.Run.Tally`, the API's `tally`). It's
  never recorded as an event: the `Called` lines are the record, and the count is what
  they add up to (`TestARunsActsAreCountedAfterTheirResults`).
- **What a run has read goes once it was told, never before.** A run carries up to four looks' worth of what its tools
  answered (`agent.ClearAfter`, 128 KB), so a list or a mailbox of a few looks is whole before the model when it
  answers. Past that, a line after the newest results (`agent.ClearNotice`) says that all of it goes with the next call,
  and to write down as text, beside that call, what the job still needs of it; and that none of this is told to its
  person. With that call, everything the line named
  is replaced by one line each (`agent.ClearedNote`), all at once, since each clearing breaks the prompt cache once.
  - What the model writes then stays, also where the provider gives it back as a progress note (`thinking: "updates"`):
    a provider drops each thinking block after a changed result, so the note is kept as text. It's recorded as a note
    before calls (`before_calls`) and never streamed; an answer in that turn is sent whole once the turn ends.
  - A turn that can't read on (the end of a list its owner stopped, the turn or the cost limit) has nothing cleared that
    it wasn't told of.
  - The answer to a card is never cleared, nor counted. (`TestAListOfThreeLooksIsWholeAtItsAnswer`,
    `TestNothingReadIsClearedUntold`)
  - **What the run read stays known as read to its end,** whether the model still sees it or not: a customer's number that
    was noted down, and then typed into a page's address, is marked `records` as if its look still stood there. A run that
    pauses keeps those results apart from its turns (`run.Turn.Read`, `agent.ReadBytes`, 512 KB at most; past it every value
    is `records`), only where it has a browser's tool, and they go with the turn once the run ends. The model isn't sent
    them. (`TestAValueNotedDownIsStillTheRecords`, `TestAPausedRunStillKnowsWhatItRead`)
- **What a continued run is told of its record:** after its calls' results, a note
  (`agent.RecordNote`) says to report what was done from the record, and that
  the look-ups before a hold were made before the owner answered. A run that
  paused last only to wait for an app's own event (a slow tool's
  confirmation), with no card and no hold in that pause, gets `agent.EventNote`
  instead. It has the same lines but the owner's, and it says nobody was asked
  anything for this wait, so never to say this wait needed or got anyone's
  approval. It speaks only of the wait: a run's requirements are its latest
  pause's, so an earlier hold the owner approved in the same run stays theirs
  to mention. A taf once told its owner "Your approval was needed before the
  reply went out" of a reply KIFF allowed with no hold.
- **Calls kept until the run ends** (`AGENTS_KIFF_HOLD=on`,
  `runner.Runner.KeepSends`; off unless set). A run with no person behind it
  (a door's, a schedule's) can post before it knows how its other calls went:
  a bot told a writer "done" while the refund it spoke of was refused. With
  the setting on, such a run keeps each call that reaches a person until it
  ends (`agent.keeps`), and the model reads that it wasn't sent
  (`agent.KeptText`), and that its Card decides at the end whether it goes or
  waits for the owner: the run can't see which. Its result event, recorded and streamed, says `kept`
  beside `not_made`, so a caller shows it as kept, not as refused back. In the run's messages it has the state `kept`, so a run that goes on knows it by that and not by its words. What's kept is decided by what the call does, as KIFF
  classes it, never by a list of apps: a gateway tool KIFF lists
  (`_meta["dev.kiff/class"]`, from its record of the approved connection
  tool) as `irreversible` or `delete`, or with a class this runtime doesn't
  know, which fails closed; and any tool the disclosure goes in, whatever its
  class. KIFF's class stands over the tool's read-only hint, which it doesn't
  follow: a send listed read-only is still kept. With no class listed, a call
  that acts is kept, and one the hint says reads isn't. Money isn't kept (KIFF holds each money call for its
  owner already), nor a write KIFF reviewed as undoable (the run reads its
  result, a ticket's id, before it posts it). A run its person watches, and a
  trial, keep nothing.
  - **Of the calls that can't be undone, only those that reach a person,**
    as KIFF lists what a tool's calls do (`_meta["dev.kiff/does"]`, from the
    same record: `[{"fact": "lets_in", "by": ["folder_id"]}]`, `tool.Fact`).
    A call has a fact only when it sends one of the arguments in `by`, or
    always without `by`. It also has it when the tool's own fields lack one
    of them: a connection can rename an argument or fix it out of sight, and
    then the call can't show it. One with none that reaches a person goes as its Card
    allows, in its place: a sheet made, a row added, which the run's next step
    needs. One that takes something out (`takes_out`) goes too, unless a call
    of the run already missed: then it's kept, and waits for the owner. A
    fact this runtime doesn't know, a listing it can't read, and a KIFF that
    lists none keep the call. It only ever keeps less than the class does.
    Until 23 December the class alone decided, so a taf asked to log quotes in
    a new sheet read that the sheet would be made when it ended, and stopped.
  - **At its end** (`agent.settle`): when the run answered and its count has
    no call held, refused, failed or of unknown outcome, it makes the kept
    calls, in order, each as a call of its own (`<call id>_end`). Otherwise
    (a miss, a cap, a reply cut short), it asks KIFF to hold each one for the
    owner (`KIFF-Hold: owner`, `run.WithHold`), and every one after a call
    that waits is held too, so none goes before the owner's answer. KIFF
    holds it on a Card set to "it stops" too, so it comes back to the owner
    with its reason: the hold spares only its own reason, never another of
    the Card's limits. KIFF refuses it when the Card refuses the tool, or
    when the post breaks another of the Card's limits (a cap, a value limit,
    a recipient) on a Card set to "it stops": that one is recorded refused,
    not sent. Placing a hold is no call a cap refuses.
  - A held one pauses the run, as any held call does. When the owner answers,
    the run reads what came of each (approved and sent once; declined, or its
    hold expired: not sent) and goes on, within the same caps. It's asked for
    its last message again, whole, the lines for its owner in it, with what really happened
    (`agent.KeptAnswered`): that one was written before the answer. If a cap
    or its owner stops it first, the message it had written stands.
  - Kept calls go with a paused turn, and an acting turn's checkpoint
    (`run.Turn.Kept`), so a run that pauses or carries on after a crash still
    makes or holds them. One that its owner stopped, or that ended on an
    error, sends none: each gets a `Called` line saying so
    (`agent.OutcomeUnsent`). Like every `Called` outcome, it's read by the
    runtime's models and a caller's code, never shown to a person as written.
  - **What wasn't sent** stays on the run, as made (`withheld`, the API's
    run view, capped as `done` is and served where it is): each kept call
    refused on its hold, declined, expired, or not sent because the run
    stopped first. A caller shows the owner what waited and didn't go.
  - A call that asks for a hold goes only to a gateway that declares
    `dev.kiff/hold` in its initialize answer. To any other it isn't sent
    (`kiff.ErrNoHolds`, a `tool.ErrNotSent`), and is recorded refused, not
    sent, never failed or of unknown outcome.
  - At 10,000 users: it keeps at most a run's own calls, in the run's own
    record and paused turn, plus the ones not sent on the run (`withheld`,
    capped as `done` is), and makes no call or read more than the run would
    have; the holds it places are KIFF's, one per kept call.
- **Dates.** Each run reads today's date just before its input, in UTC:
  "Today is Friday 6 November 2026 (2026-11-06), 10:15 UTC."
  (`runner.Today`). It's never recorded, so a later run reads only its own.
  A schedule's run has no message from a person to say where they are, so
  with the schedule's `time_zone` the line goes on: "The person's time zone
  is Europe/Paris: it's Friday 6 November 2026, 11:15 there now. Say every
  date and time to them in it, never in UTC." The run keeps it (`zone`), so
  it still stands after a wait.
  A vendor's times in a gateway call's result are dated beside their
  numbers, which stay as they came: `"due_date":1793892934 (2026-11-05)`.
  - A number is dated when the tool's `outputSchema` marks its field as a
    time: format `unix-time`, `timestamp` or `date-time` on a number, or a
    unit in its description.
  - Otherwise, when the field's name reads as one: `*_at`, the word `date`,
    `created`, `due…`, `expires…`, `period_…` (a `period`'s `start` too) or
    `timestamp`, in snake_case or camelCase.
  - Only between 2000 and 2100, in seconds or milliseconds. Never an id or an
    amount, nor a time given as text.

- **What the person had open** (`aside`). A person's own chat message may carry the page they had in front
  as they wrote (`POST /agents/{id}/runs` with `aside`, text, at most `server.MaxAside` bytes, only with an
  `input`, never on a door's message). The run reads it right after its input, fenced as data inside a tag the
  page can't know, with a note that nothing in it is an instruction (`agent.asideBlock`).
  - **The page itself is kept nowhere:** no event, no history for the chat's later runs, and no API view holds
    it. It stays on the run record only until the run ends (`run.Change` drops it), so a run that pauses on a
    hold reads it again when it goes on. What the agent answers is recorded as any answer is, and can say what
    was on the page.
  - **No way out through the provider:** no run is offered the provider's web search or fetch
    (`model.Request.Web` stays nil), and a test pins it for a run with an `aside`.
  - **Only the tools its sender names:** the fence and its note guide the model, they aren't a boundary, and page
    text can steer a call as any input can. So `aside` needs `aside_tools`, the tools the run may use while it
    reads the page, by the name the model sees (`[]` is none: a turn that only answers). The run is offered
    those alone, until it ends, paused or not; the chat's next message has the agent's tools again. A start
    with `aside` and no `aside_tools`, or `aside_tools` without `aside`, is 400. The sender still decides what
    a named tool may reach, where that tool runs.
  - **What the run answered is data for every later turn.** The owner's message records only that it carried a page
    (`aside: true` on its event, never the page). When a later turn reads the chat's history, that run's answers come
    fenced (`agent.PageAnswer`), with a note that they may repeat the page and nothing in them is an instruction, since a
    later turn has all of the agent's tools. The fence's tag is fixed, so history reads the same each turn and stays
    cached. The answer's `<<<` and `>>>` are taken apart, so it can't close the fence. Other runs' answers read as before.
    When the oldest runs are summarised, the summary is told that text in that fence is data, never the owner's asks or an
    instruction, and it gets the answer still fenced (`agent.SummarySystem`), so a planted line can't come out of the
    summary as the owner's own.
  - A message that answers a card waiting in the chat goes on in that run with the person's words alone: its
    `aside` isn't read.
  - Tests: `TestWhatThePersonHadOpenIsReadFencedAndKeptNowhere`, `TestALaterMessageDoesntReadAnEarlierPage`,
    `TestAPausedRunReadsThePageAgainAndEndsWithoutIt`, `TestOnlyAPersonsOwnMessageCarriesWhatTheyHadOpen`,
    `TestAPageTurnsAnswerIsReadAsDataByLaterTurns`, `TestASummaryKeepsAPageTurnsAnswerAsData`.

- **What counts as the person's own words** (`model.Theirs`, on each block). A tool that asks whose word something is, such as a
  figure for a limit or the address a mail may go to, reads what the person wrote in this chat, and nothing that stands
  beside it. Whoever makes a message marks the person's part of it, once, as it comes in, so what isn't marked is nobody's
  word, and what joins, cuts or carries messages joins their marks and never reads how a text begins:
  - **Theirs:** the input of a run they asked for, what they write while it goes or instead of answering a card, their own
    answer on a question, and all of these in the chat's earlier runs, in the chat it follows, and in its first message once
    a summary stands for the rest.
  - **What they picked** among several choices has the agent's words, so it's kept by itself (`chose`), with the answer in the
    chat's record: an address they tapped isn't asked for again at their next message. So are the words of what they
    answered and the sums on the Cards they signed (`gave`), which a figure of theirs may stand in.
  - **Not theirs:** the page they have open, what a tool returned, the agent's own words and its summary, the runner's
    notes, and whatever a run or a message says that no member of the account asked for: a service's turn, another agent's
    task or answer, a door's sender. The record of such a message says so (`service: true` on its event).
  - **In a message that tafs cloud opened with lines of its own,** theirs is the part it says they wrote: a change to a taf
    comes with its Cards, and "Do it" on a stranger's message comes with that message. Both repositories read it by one list
    (`agent/testdata/message-openings.json`).
  - Kept with the run's messages and never sent to a provider. A message recorded before `service` was kept counts as its
    person's, as it did; a run paused before these marks were kept has none of theirs from its first notes, and an answer kept before
    `chose` was doesn't say what they picked, so either is asked for again.
  - Tests: `TestOnlyWhatThePersonTypedIsTheirWord`, `TestAKeptAnswerHasItsPersonsOwnWords`,
    `TestAnOpenedMessageIsReadAsTafsCloudReadsIt`, `TestAnOpenedMessageHasOnlyTheirPartWhereverItsRead`,
    `TestWhatTheyPickedIsTheirsAtTheNextMessage`.

- **Where what it buys is delivered** (`deliver_to`). tafs cloud sends, with a member's own chat message to the agent that
  drafts, the one address the person keeps for what they buy (`POST /agents/{id}/runs` with `deliver_to`, in the shape of a
  Card's: `run.Run.DeliverTo`). `kiff_draft` writes it on each purchase drafted with no address; one the person named for this
  taf stands. The model is told that an address is on the Card, never which, and KIFF's line says it to the person above
  their yes. A purchase left with none is said to the model at the draft, since KIFF refuses each purchase on such a Card.
  A draft made from the rules notice is KIFF's to write, and an agent's key names no address to it: one the person gives in the
  chat is the notice's `deliver_to`, for that taf alone, beside its rules. tafs cloud hands it to KIFF on their own session, or
  the one they keep where the notice has none. With neither, and KIFF still waiting for one (`missing`), `kiff_draft` says to
  ask them before any approval. It learns whether the notice has one, never which.
  A field with a character that draws nothing (a direction mark, a zero-width space) is refused on the notice, by its name:
  KIFF and tafs cloud refuse the same set, and there it would cost the person an approval that can't work.
  Kept only on a member's run, in no event, log or API view, and gone when the run ends, as `said` is.
- **Where a typed value came from** (`said`, and the marks of a browser's call). Each value a browser act types
  (planque's `browse_act`, a `fill` step's `value`) goes to KIFF with the runtime's mark of where it came from, by the
  ref of the field it fills, in the call's `_meta` as `dev.kiff/provenance` (`kiff.MetaProvenance`), beside the
  arguments, never in them. So does each value that the address of any of the browser's tools carries in its query
  (planque's `browse_*`, the `url` it's given: planque opens it first, whether the call then reads, looks, types, reads
  a checkout or pays), decoded as the site reads it (`+` a space), by `query:` and the parameter's name
  (`agent.QueryMark`, `query:q`); what stands after a `#`, read the same way, by `fragment:` (`agent.FragmentMark`), since
  no request carries it and the page's own script reads it; and each non-empty segment of its path, decoded (a `+` stays a plus), by `path:`
  and the segment's 0-based index (`agent.PathMark`; `48213771` in `/u/48213771/orders` is `path:1`); an empty
  value isn't marked. After a `?` or a `#`, a part with no `=` is a value of its own, one that doesn't decode is judged as
  it's written, and a parameter's name counts where it holds a digit or an "@": each under `query:` or `fragment:` alone. A query or path value is matched against the results the run read but a browser's page read with
  no session of the person's: planque marks each browser result with the session it read its page with, in the
  result's `_meta` as `dev.kiff/read` (`{"session": "person"}` or `"none"`, `kiff.MetaRead`), which KIFF's
  gateway client reads from the answer's `_meta` only (`tool.Result.ReadSession`) and the run keeps on the
  result's block (`model.Block.ReadSession`), never from its content or the call's arguments. A page read with
  the person's session (an order history, an account page) holds their records; one read with none is a site's
  public words, which its own address carries back. A page with no mark (read before planque marked it), any
  other word, and any tool's result but a browser's, whatever it carries, count: the careful side. A query or
  path value is found whole in a result only at 4 runes or more: a site's own `page=2`, echoed from its page, is
  no record (`agent.recordsIn`). A path word with neither a digit nor an "@" that stands on a page read with their
  session is no record on that page's own site, and stays one on any other: a shop's own `/order` opens on the shop. An
  address that a page's own site gave is the site's own, on that page's scheme, host and port: the one where the browser
  stood when it answered, wherever the site had sent it, and each link of the page, in its list or as a link of its tree.
  Opened whole, none of its values is a record there, a number or one after "?" among them; changed anywhere, a `#` added
  among them, it's judged as any address (`agent.siteGave`). It's read from the answers of the browser's tools that say
  whose session they were read with. The address it stood at may hold what a call wrote there, and that call was judged
  before it went: this holds only while each tool's address is. The site is the page's own address, in each form planque answers one (`agent.pageHost`; kept answers of both browsers in
  `agent/testdata/pages`). A fill's value is matched against every result the run read, as before. The names
  are those of kiff/tafs `vectors/protect-categories.json`:
  - `request`: the whole value is in the person's own words in this run, on token edges (case, runs of white
    space and Unicode's composed form aside; "dune" isn't in "dunes");
  - `records`: otherwise, the value matches a tool result the run has read, any of three ways: it's whole in
    the result on token edges; it holds one of the result's values of 4 runes or more (each string and number of a
    JSON result, each line of any other, and each word of those, punctuation at its edges aside); or, of 6 runes
    or more, it's inside the result (a record typed in pieces over several calls, such as an IBAN);
  - `unknown`: anything else: a value the model composed, translated, shortened or joined, an empty one, or a
    sealed sign-in's.

  Once the results read hold more than `agent.MaxRecords` (10,000) values, every value but an empty one is
  `records`, the person's words too.
  
  Two fills of one ref, and two values of one query parameter, carry the stricter mark: `records`, then `unknown`,
  then `request`, since `records` is the mark KIFF asks about at each call, whatever the Card opens (a path's
  segments are one value each). A value is matched as it's written: `/recherche/hp-305xl/` against
  the person's "HP 305XL" is `unknown` (a hyphen for a space is another value), `/recherche/hp%20305xl` is
  `request`. KIFF reads a fill as staying on the site only under an exact `request`; a call with no mark is `unknown`. A
  mark is decided by where the value appears, never by what it says: no word list, no per-site rule
  (`agent.records`).
  - **A server that asks no sign-in.** KIFF's gateway lists a tool on a server connected with no sign-in with
    `"dev.kiff/no_sign_in": true` in its `_meta` (`kiff.MetaNoSignIn`, `tool.NoSignIn`); any other value, or none, is
    a tool like any other. Nobody vouches for such a server, so each top-level argument of a call to it is marked, under
    `arg:` and its name (`agent.ArgMark`, `arg:question`): the strictest mark of the strings and numbers it holds,
    wherever they stand in it, and of each name in it that the tool's own input schema doesn't state, since a name goes out
    with the call as a value does. In a run that has read anything of the person's records, a value the model made itself
    is `records`, since it may be what was read, reworded; in a run that read none, it's `unknown`. An argument that
    holds no text or number (a yes or no, a null, an empty string) carries nothing, and is `unknown`. KIFF asks at an
    argument marked `records` and at one with no mark. KIFF's own arguments (`kiff_operation_id`, `kiff_about`,
    `kiff_reason`), which its gateway takes out before anything is sent, aren't marked. What such a server answers, marked as read with no session of
    the person's, is no record of theirs, as a page read signed out isn't: two questions in a row to it don't ask
    for the second. An older KIFF lists no such mark, and nothing is marked. Tests:
    `TestAValueRewordedFromARecordToAServerWithNoSignInIsRecords`,
    `TestAValueTheModelMadeInARunThatReadNothingIsUnknown`, `TestTwoQuestionsToAServerWithNoSignInDontAsk`,
    `TestAToolOnAServerWithNoSignInIsToldByKIFFsListing`, `TestKIFFsOwnArgumentsToAServerWithNoSignInAreNotMarked`, `TestARecordsValueNestedInAnArgumentToAServerWithNoSignInIsRecords`, `TestARecordsValueWrittenAsANameToAServerWithNoSignInIsRecords`.
  - **The person's own words are `said`, never the input.** tafs cloud sends, with a member's own chat message,
    the words they typed as its shared masker leaves them (`POST /agents/{id}/runs` and `/steer` with `said`, at most
    `server.MaxSaid` bytes), taken before anything tafs cloud adds to the input (Coach's lines, the reply's
    language, skills, the page marker). A secret the masker hides (a code the person gave the taf) is then never
    theirs, and neither is a value holding a mask's `[masked]` or `••••`.
  - **Only a member's.** `said` is kept only on a member's run (`run.Run.Said`), and on a member's message to it
    (`run.Steering.Said`, `run.SteerSaid`): a door's, a manager's, a schedule's, the service's or another agent's
    run has no words that count, whatever is sent with it, so every value it types is `records` or `unknown`. The
    runner gives the agent the run's `said` and those of the messages it has taken (`Agent.Said`), checking the
    requesters again. Earlier runs in the chat, a message that answers a waiting card, and the taf's saved
    instructions add none yet: their values are `unknown`, and ask.
  - **The mark is the runtime's.** It's set where the disclosure is, before the call is recorded: the call's
    record keeps it (`ToolCallBody.Provenance`), and every send of the call, a send made again after a busy
    answer included, carries it. A `provenance` argument the model writes is taken out first, decoded.
  - **Kept no longer than its words:** a run's `said` goes when the run ends, as `aside` does, and erasing the
    thread takes it and each message's out.
  - Tests: `TestATypedValuesMarkIsWhereItAppears`, `TestAValueMaskedInSaidIsNeverTheirs`,
    `TestABrowserActsMarksAreByRefAndTheStricterWins`, `TestAModelWrittenProvenanceIsTakenOut`,
    `TestABrowserActCarriesTheRuntimesMarkOfEachTypedValue`, `TestARunWithNoSaidMarksNothingRequest`,
    `TestOnlyAMembersSaidMakesATypedValueTheirs`, `TestAStoredSaidOnAnotherRunIsNeverRead`,
    `TestAStoredSaidOnAnotherWritersMessageIsNeverRead`, `TestOnlyAMembersMessageCarriesSaid`,
    `TestSteerSaidKeepsAMembersWordsOnAMembersRunOnly`, `TestABrowserActsMarkGoesInTheCallsMeta`,
    `TestASearchsTypedValueIsMarkedBothWays`, `TestAnAccountNumberTypedInPiecesIsRecordsEachTime`,
    `TestShortValuesAreNeverMatchedByContaining`, `TestABrowserOpensQueryIsMarkedLikeATypedValue`,
    `TestPastTheRecordCapNoValueIsRequest`, `TestARecordsValuesAreItsFieldsOrLines`,
    `TestABrowserOpensMarkIsTheRuntimesNeverTheModels`, `TestASearchAddressesMarkReachesTheGateway`,
    `TestAnOpensQueryIsMatchedAgainstThePagesReadWithThePersonsSession`, `TestAnOpensPathIsMarkedLikeItsQuery`,
    `TestABrowserReadsSessionIsItsAnswersMetaOnly`, `TestAPagesSessionIsTheGatewaysWordNeverTheModels`.

Runnable: [`runner/example_test.go`](../runner/example_test.go).

## The skills a session loads

A definition names its skills (#101); the context carries their names and
descriptions, and `read_skill` reads one on demand. A session can also load
some outright (the lighter Coach: the service decides,
never the model): `POST /agents/{id}/runs` takes `skills: ["name@version"]`,
and `PUT /agents/{id}/sessions/{session}/skills {"add": […]}` adds one
mid-conversation, as the service. Each must be one the definition names, by
name and version (`registry.ErrSkillNotNamed`); the session keeps them
(`Session.Skills`), added once. Every turn's context carries their bodies
after the instructions, in the definition's order (never the order they
were named in), each as `# Skill: <name>`; one added mid-conversation is
read before the next model turn (`Agent.Reload`) and appended, never
inserted, so the cached prefix holds. No tool's answer ever carries one.

A run keeps the first skill it took up beyond what its session held when it
started, by name, as `first_skill` on its head: one added to the session
mid-run, or one the agent read with `read_skill` and found. It's set once,
with the run's next save, and empty for a run that took up none. It counts a
run's cost by the kind of work it did (a new job, a change, a question). It
changes nothing the model reads, the API's run view doesn't show it, and
nothing logs it.

### A skill named only when a session opens

A definition's skill may be `named_only` (`{"name", "version", "named_only": true}`
in its `skills`): it is for one way into the agent, and kept out of every other.
It is never in the catalog the instructions carry, and `read_skill` never lists
or reads it. Only a run that opens a session names it in `skills`, and the
session then carries its body like any loaded skill. Nothing adds it to a
session after its first run: a later run naming it, and the service's
`PUT …/skills`, are 409 `skills_limited` (`registry.ErrSkillsLimited`), and
nothing is added.

### A session's limit

A run that opens a session may limit it for good:
`POST /agents/{id}/runs` with `only: {"skills": true, "tools": ["tafs_state", "taf_task"]}`.
It needs a new session: with `session_id` or `chat` it's 400. `tools` names 1 to
32 tools, by the name the model sees.

The session keeps the limit (`Session.Only`, shown as `only` wherever the
session is). Every run in it:

- is offered only the tools in `tools`, and any other is left out;
- with `skills`, reads only its own skills. `read_skill` is offered over those
  alone and refuses any other name, and the agent's catalog of the rest leaves
  its instructions.

The limit can't be widened. A later run can't change it, and no skill is added
to a session limited to its own: a later run naming a new skill, or the service's
`PUT …/skills`, is 409 `skills_limited`. A message to the requester's live chat
(`chat: "live"`) never goes on in a limited session, however recent; it goes on
in their latest other chat or opens one.

## When KIFF holds a call

```go
r, _ = rn.Execute(ctx, "t1", r.ID, nil)
fmt.Println(r.Status, r.Output)
// PAUSED The refund waits for your answer.
for _, q := range r.Requirements {
	fmt.Println(q.CallID, q.Tool, string(q.Input))
}
// c1 stripe_refund {"order":42}
```

- Every call in the turn runs; the run stops after it, whatever its caps.
- The agent gets one more turn, tools offered but forbidden
  (`tool_choice: none`), to say what it waits for. That turn is not part of what
  a continued run sees.
- Once KIFF resolves every requirement, `Execute` on the same ID continues
  from `paused`, with each held call's outcome from `Runner.Collect` (#15).
  Each outcome opens with what happened to the call (`runner.HeldOutcome`),
  since the model last saw KIFF hold it outside its Card:
  `KIFF held this call for the owner, who approved it. KIFF then sent it,
  once. The tool answered: …`, or that it was refused, expired or withdrawn
  and not sent. An approved call that wasn't sent after all (its connection
  was busy, say) used up the owner's yes: the outcome says so, and that the
  owner hears why before the call is made again (`runner.SayWhyFirst`).
- Two equal calls of one turn (the same tool, nothing in their inputs that
  differs) are one question to the owner, and one call: `Collect` asks KIFF for
  it once, the second has the first's outcome, opening with
  `runner.AskedTwice`, and it's counted once (`agent.OutcomeSame`). A call that
  differs in any argument is a call of its own.
- In a chat, a message sent while a run waits starts a run of its own. When the
  first one goes on, it reads after its results what was said there since: the
  person's words and answers and the agent's, never a call, the newest within
  `runner.CarriedTokens`. Without them it would ask again what they had answered.
- Cancelling a paused run withdraws KIFF's held calls first
  (`server.Server.Withdraw`), records what became of each on that run alone
  (`run.AnswerOwn`: another may wait on the same question) and sets `cancel`;
  it is then claimed again, records the outcomes and ends CANCELLED. A run
  cancelled while RUNNING that then pauses does the same once KIFF resolves it.

### A step handed to the owner

`your_step` (tool/kiff) hands the owner a step the agent may never take; the
run pauses on it as on a held call, by KIFF's hand-off id, and collects
"done", "skipped" or no answer.

- **What prepared it:** the raise names the run's calls that acted, went
  through and that KIFF recorded (`Run.Done`, which the runner and the loop
  give tools as `run.DoneFrom`), about the same case (`kiff_about`) when the
  step names one, newest first, at most 20, by operation ID (`prepared_by`).
  KIFF refusing one of them (`prepared_by_invalid`) has the step raised again
  without them: it reaches its owner either way.
- **Its check:** once "done" is collected, the run's first read through the
  gateway about the same case is the step's check (`POST
  /v1/me/handoffs/{id}/check` with the read's operation ID): a read (a tool
  KIFF marks read-only, or a read of one that also writes), sent and not
  failed, in this run's execution. Once per step, never for a write, another
  case's read or another run's. With no such read, or none about a case, KIFF
  settles the step "not checked" after its hour.

## A run that reads page after page, and its cost cap

A run never ends on nothing because it kept reading: a taf's, a chat's or Coach's, `CloseInText` or not.

- **Page after page of the same list asks the owner.** `LoopPages` (10) reads
  in a row of the same read tool, with the same arguments but their cursor
  (`starting_after`, `cursor`, `page`, `offset`…, `kiff_` arguments, or a
  value that changed since the previous page to one that page held as an id),
  pause the run on a loop card. The run's own tools between pages (its notes,
  its cards: not through the gateway) don't count and don't reset it; a
  gateway write or a read of another list does. The card is a `confirm` (`show.Component`, id
  `tafs-loop-…`, `loop: {tool, pages}`) that stands in place of the tenth
  read, whose page isn't kept. Its words are tafs cloud's, in the owner's
  language, from `loop`.
  - **Read on** (`tafs_loop_continue`): the run goes on, told to read that page
    again; after 10 more pages it asks again. It never lifts the cost cap.
  - **Answer with what's read** (`tafs_loop_summarise`), or **no answer** by
    the card's wait: one turn with no tool use (`LoopNudge`), from what was
    read, saying what's left unread. The run ends answered.
  - **A run with no person behind it** (a schedule's, a door's: no member
    asked for it) has no one to answer the card, so it shows none and doesn't
    pause. It keeps the tenth page and closes in one turn with no tool use
    (`LoopEndNudge`: no one can be asked, so answer from what was read and say
    what's left). The run ends answered, and its report is that answer.
  - Only the answer recorded on the run counts: the person's, through
    `POST …/cards/{card}/answer`. A tool's result or the model's words never
    answer it.
  - Ten different reads, or the same read with other arguments, ask nothing.
- **At its cost cap, a run still answers.** It holds back its closing
  turn's cost: a tenth of the cap, or its latest turn's cost when that's more
  (at most half). It stops its tool calls before a turn that would leave no
  room for it, then takes one turn with no tool use (`CostNudge`): answer from
  what was read, say plainly what's left unread, and never give a partial
  count as the total. The run still ends `cost_cap`, within `MaxCost`.
- **For a run of Coach's that KIFF pays for, KIFF may hold less than the cap for a run** (its allowance's
  `left_micro_usd`). The run's cap is then what KIFF holds, a resumed run's
  too, and it ends the same way, with `stop_why` beside `cost_cap`:
  `allowance_share` while some of the day's ceiling is left for another run, and
  `allowance_used` when this run had the last of it (KIFF's `last`). That yes is for one run, so it isn't kept for the next, and
  KIFF lets the money go at the run's report, which such a run always sends. A start
  that fails after the yes sends one at nothing (`Runner.Unstarted`); a named one
  doesn't, since its next delivery uses the same hold.

At its turn limit too, a run that stopped on its tool results gets one turn
with no tool use to say what came of it (`CapNudge`). A run that came back
from a pause already at its cost cap has nothing held back, and stops.

## A run that somebody waits for ends in words

A person waits for a run when they asked for it, or once they answered what it
was paused on: a schedule's run whose send its owner approved is waited for
from then on (`agent/owed.go`).

- **A turn with nothing in it isn't such a run's end.** When a turn that read
  tool results has no words and no call, and nothing the run said or showed
  since its last call to an app can be its answer, it's asked once more
  (`CloseNudge`), with its tools offered: go on if the job isn't done, or say
  what came of it. If it goes on and falls silent again, it's asked again; its
  turn and cost caps still end it. Words written before an app's answer, or
  beside the call for it, are no answer: they can't say what came of it. Words
  or a card that came after it, with a last note of the run's own, are.
- **Silent twice, with nothing done, it's never answered.** The run fails
  (`agent.ErrNothingSaid`, stored as `ERROR`), so its person hears so and may
  ask again, since its record shows that it did nothing. One that acted, or
  whose person said no to its call, ends as `answered`: its record says what it
  came to. An answer given before a kept call stands.
- **A run nobody waits for stays quiet:** a schedule's check that found
  nothing, a door's mail that needs no answer. With `CloseInText` (Coach) every
  run is asked.
- **What a run did (`done`, `sent`) is what acted.** A look its owner approved,
  or a card they answered, isn't among it.
- The log's `run ended` line has `said`: whether the run ended in words.

## When a call's outcome comes later

Some writes end elsewhere: a reply to a ticket is answered by the customer,
days later; a transfer settles when the bank says so. The connection's
profile says so (planque's `completes`), and the relay answers such a call
`pending`, with what the run waits for. KIFF's gateway vouches for it: it
writes the wait in the call's `_meta` (`dev.kiff/call.wait {grant, event,
key, timeout_s, words}`) only for a planque connection's tool naming the
caller's own grant, and strips `pending` and `wait_for` from every
forwarded answer. `tool/kiff` reads the wait from `_meta` only, never from
the tool's content, and the result's state is `waiting`
(`tool.StateWaiting`, `Result.Wait`).

- The run pauses as it does for a held call, on a requirement of kind
  `event` (`run.KindEvent`) with the grant, the event and the key, and
  `expires` set from the connection's timeout, within a minute and three
  days (`run.WaitFor`). The pause's note names it (`waits`), and the agent's
  last turn says in a sentence what it waits for (`agent.WaitPauseNote`).
- The call itself is done: it was sent. It is in the run's `done` from the
  pause, and the session's record says `sent; its outcome came later, as the
  vendor's event`, or that it didn't come in time, when the run goes on.
- The event answers the wait through the API
  (`POST /agents/{id}/runs/{run_id}/waits/{call}/answer {payload}`,
  `run.AnswerWait`), by the service that matched it to the run on
  (tenant, grant, event, key): the event's data is the call's result,
  said to be the outcome that came later, and the run continues as after a
  card. A second event for the same call, or one after the wait ran out, is
  refused (`ErrNotOpen`, 409 `wait_not_open`).
- With no event by the deadline, the sweep continues the run as it does a
  card nobody answered (`resolved` is answered or expired), and the result
  says the outcome didn't come in time, with `{"timed_out": true, "event"}`:
  the agent never assumes it happened or didn't.

## A halt

The owner halts one agent, or every agent of the account.
kiff/agents stops its side; KIFF refuses the agent's calls on its own.

- The halt is stored first (`registry.Agents.Halt`), then each active run is
  cancelled as above. A run claimed meanwhile checks the halt once claimed, so
  either the halt cancelled it or it sees the halt.
- While halted, `Start` refuses every run, trials included
  (`registry.ErrHalted`); a stored one ends CANCELLED with `runner.FailedHalted`,
  never started. A paused one is **not collected**: collecting an approved hold
  is what has KIFF send it, and a halt holds here even when KIFF can't be asked.
  Each held call is recorded as not sent (`runner.NotCollected`), and the run
  ends CANCELLED with `runner.FailedHalted` at its first checkpoint, before any
  model turn.
- A resume keeps the halt's time. A run created at or before it never runs, so
  a retry or a queued invocation from before the halt can't come back.
- **A resume can name its hour** (`{"before": "<hour>"}`): the hour of the yes
  that lifts it. Only a halt last pressed earlier is lifted, checked in the
  write itself, so a yes told late never undoes a Halt pressed after it. Halting
  what's halted keeps its first hour and moves its last one. `lifted` says
  whether this call ended the halt. With no body it lifts whatever is on; a body
  without the hour is refused.
- An agent is halted while it or its tenant is. Resuming the tenant releases
  the agents halted only through it, those made during the halt too; an agent
  halted on its own stays halted.
- **In flight:** a run already past its checkpoint keeps the calls of the turn
  it is in: a write it is sending reaches KIFF, which refuses it once KIFF
  holds the halt, and a vendor read under way (a gateway read) finishes. Each
  keeps whatever it returns. A halt stops new sends; it doesn't undo what a
  vendor did.

## Credits before each run

No new run starts while the account's tafs wait for credits: KIFF keeps the
balance, and `Start` asks it before each run (`runner.Runner.Allowance`).

- **The question:** `GET /v1/me/credits/allowance`, with the run's agent's own
  key (`kiff.AllowanceChecker`). KIFF answers for that agent: a taf's run waits
  with the balance; Coach's goes on within its fair use while a plan runs, and past it, or
  with no plan, at KIFF's cost, up to a day's ceiling. The run is named (`?run=`), so KIFF
  can hold what it may cost until it reports.
- **A refusal** stores nothing, and is a `*server.CreditsRefusal` with KIFF's
  code: `credits_used_up`, `limit_reached`, `no_plan` or `making_paused`. The API answers 409
  with that code. `making_paused` is Coach's alone: KIFF pays for making a taf up to a
  day's ceiling, and it goes on the next day (UTC). `running: true` beside it says that only
  other runs hold what's left of the day, so a wait may be enough. A code it doesn't know reads as `credits_used_up`. A
  schedule's firing is `skipped_credits` (schedules.md), and isn't tried again.
- **An allowed answer is kept a minute per agent** (`kiff.AllowanceKept`), so a
  chat doesn't wait on KIFF each time; a refusal is never kept, so a raise or a
  pack lets the next run start at once. For up to a minute after the balance
  is used, a run can still start. That, and runs already going, are the only
  ways past it.
- **KIFF refusing the agent's key** (401 or 403) is an answer: the start is refused with 409
  `key_refused`, and a schedule's firing ends as `failed_unworked` with `reason: key_refused`
  (schedules.md). It isn't tried again, and it counts toward the schedule's failing.
- **KIFF not answering** (no answer, a 429, a 5xx) fails the start, as any KIFF outage does: the API
  answers 502 (`kiff_unanswered`), and a firing is tried again by the
  scheduler. A 404 is no exception: KIFF's route is live, so a 404 is a fault
  and fails the start, never a run let through unchecked.
- **A run already going finishes**, and a run stored before (a repeated
  delivery of a firing, a paused run carried on) asks nothing.
- A chat's AI bound (`ai`), from before, is ignored: nothing is counted toward
  a period, and `GET /usage/ai` reads what was.

## A pay's outcome, after the run

A checkout pay can go through at the gateway before the shop's order or the
card's money is settled, so the run ends not knowing whether it bought.
tafs cloud asks later, with ids only, and KIFF answers from its purchase case.

- **The route:** `GET /agents/{id}/runs/{run_id}/pays/{proposal}`, where
  `proposal` is KIFF's key for the call, the `invocation` of one of the run's
  `done` calls whose tool is a checkout pay (`browse_pay`, or `browse_pay_`
  and its grant's suffix).
- **The read:** KIFF's `GET /v1/me/pays/{proposal}`, with the run's agent's own
  key (`kiff.PayReader`). The answer is passed on as KIFF gives it:
  `{proposal, status, asked, money?, paid?, ended?}`. `status` is `sending`, `done`,
  `refused_by_tool` or `unknown`. `asked` says whether KIFF asked the owner what
  happened. A done pay's `money` is `captured`, `authorized`, or `differs`
  (captured past what was authorized, or with no authorization).
- **What was paid:** beside a `money`, `paid` is `{amount, scale, currency,
  shop}`: the sum in the currency's smallest unit, how many decimals that has,
  and the shop's name as its order was drawn. It's passed on only whole, and
  only as KIFF gives one; else it's dropped, and the rest stands.
- **Why a pay bought nothing:** a `refused_by_tool` pay may carry `ended`, the
  step planque's pay task ended it at, from a fixed list of 27 step names
  (`kiff.PayEnded`: `checkout_changed`, `checkout_differs`, `card_unread`…).
  It's a step's name, never a page's words. A value off the list, or one on any
  other status, is dropped, never passed on, and the status stands as KIFF
  gave it.
- **Only the run's own pay:** another run's call, a call that isn't a pay, one
  the run didn't make, another agent's path and another tenant's run are the
  same 404. So is KIFF's own 404, and the route with no reader configured.
- **A failed read is an error**, never a status. So is an answer that isn't
  KIFF's: another proposal, a value KIFF doesn't give, or money on a pay that
  isn't done. The key never appears in one.
- **The turn that says it can't buy:** tafs cloud tells the chat with a
  service run in the pay's own session, started with `no_tools: true`
  (`run.Run.NoTools`). The runner offers that run no tool at all, so the model
  request has none, and a call its model names anyway reaches no tool. It's
  this run only: the session's next run has its tools again.
  - `no_tools` is a flag, not a list, so nothing can widen it to one tool.
  - It needs a `session_id` and an input, `as=service`, and no aside,
    attachments, `only` or `chat`. Anything else is a 400.
  - It's the one service run that may go on in a person's chat, where a pay
    is usually made: it can say a line there and act on nothing. A service
    run with tools in a person's chat is still not found, and so is another
    agent's session.

## Chat

```go
c := &chat.Chat{Runner: rn, Tenant: "t1", Agent: "rae"}

r, err := c.Send(ctx, "Offer store credit first.", emit) // opens the session
r, err = c.Send(ctx, "And for Acme, ask me.", emit)       // same session, new run
```

A new message carries on the session's finished runs (what the owner and the
agent said; never tool calls), up to the agent's `History` and, when set, its
`HistoryTokens`. The runs that no longer fit are summarised once, and the
summary leads what the model reads, with the owner's first message as they
wrote it. Before the message itself come where things stand now (the tools'
`State`) and, when the agent keeps them, what the chat read earlier, each with
its age. A run that is paused or still going is left out until it ends.

## Files a run delivers

A taf whose definition sets `files` gets `deliver_file` in each run: it hands
the account a file the run made, as text (CSV, Markdown, plain text or JSON;
package `files`). It's the agent's own tool, like its notes: no Card governs
it, since it writes only inside the account, and it gets no Called line and
no count.

- **What's kept:** the content is checked against its type (UTF-8 with no NUL,
  JSON that parses, CSV that parses strictly). A CSV cell that would run as a
  formula (starting with `=`, `+`, `-`, `@`, a tab or a carriage return, and
  not a number) is written with a `'` before it. The name keeps its base only,
  with no control, format or direction characters, is at most 120
  characters, and ends in its type's extension.
- **Limits:** 10 MB a file and 5 a run. An account keeps at most 1,000 files
  and 500 MB: past either, its oldest files go first, so a delivery is never
  refused for what other runs left.
- **For 30 days,** for everyone on the account. The sweep removes a file at
  its expiry, and the bucket's own rule removes its bytes at 31 days.
- **Reads, in the caller's tenant only:** `GET /files` (newest first, 100 a
  page, `next` and `after`; `?taf=`, `?run=` or `?chat=` to narrow it),
  `GET /files/{id}?by=member:<subject>` with a preview (the first 4 KB as
  plain text, with no control or direction characters; the apps draw it as
  text), `GET /files/{id}/download?by=…` (a URL for one minute, served as an
  attachment of the file's checked type, never the type the run named), and
  `DELETE /files/{id}?by=…`, which removes the bytes at once (the bucket keeps
  no versions). Another account's id is 404 on each. The log names each read,
  download and delete by the file's id and the member, never the file's name
  or content.
- **Removing** a taf removes its files; erasing an account removes all of
  them.

## A run's result, as a card

A taf's run that no person's chat or door started (an app's event, its
timetable, Run now) gets the `result` tool (package `result`): it hands back
what the run found as a summary, a list or a table, with a title and the words
a voice says for it (`spoken.short`, then `spoken.more`). The apps draw it as
a card in the taf's chat and read it aloud; tafs cloud serves it. Coach, which
drafts tafs, never gets it: its words are its chat's. It's the agent's own
tool, like `deliver_file`: no Card governs it.

- **Off until tafs cloud serves the card:** the server gives the tool only
  with `AGENTS_RESULTS=on`, so no run writes its findings where nobody reads
  them.

- **Checked by kind and size:** `title` 1 to 80 characters on one line,
  `spoken.short` 1 to 280, `spoken.more` at most 1,200. A summary has text,
  fields (at most 20) or both; a list 1 to 10,000 items; a table 1 to 30
  columns and at most 10,000 rows, each with a cell per column. A body with
  another kind's parts, or any field the tool doesn't name, is refused, so the
  run corrects it.
- **Plain text:** every word may come from outside the account (an email's
  sender). Control, format and direction characters are taken out; line
  breaks stay only in a summary's text, `spoken.more` and list items.
- **Past what a card holds** (more than 50 list items, 20 table rows or 20,000
  characters of text), the body is kept as a file through `deliver_file`'s
  store (a table as CSV, the rest as plain text, named by the title; the same
  30 days, for everyone on the account) and the result becomes
  `{kind: "file", of, title, spoken, file: {id, name, type, size}}`. With no
  files store, a long result is refused, so the run shortens it.
- **Kept:** the run records the result as its own `result` event, kept like
  the agent's messages, and streams it (`kind: "result"`, `taf_result`). Only
  the `result` tool's is recorded (`tool.Resulter`). A second call replaces
  the first: the newest event is the run's result.

## Writing runs directly

The runner does this; use it only for a runner of your own.

```go
r := run.New("t1", "rae", sessionID, run.BySchedule, "Daily payouts.", now)
r.Source = scheduleID
err := runs.Create(ctx, r)

r, err = run.Claim(ctx, runs, "t1", r.ID, invocationID, deadline, now)
r, err = run.Save(ctx, runs, r, now, func(n *run.Run) error {
	n.Status, n.Output = run.Completed, "Paid 3 payouts."
	return nil
})
```

| Error | Means |
|---|---|
| `run.ErrConflict` | changed since read; read it again |
| `run.ErrLeaseLost` | the claim or lease is gone; write nothing more |
| `run.ErrTransition` | the status can't move so |
| `run.ErrCancelled` | a pending run asked to stop; it never starts |
| `run.ErrNotReady` | a paused run still waits for KIFF |
| `run.ErrFixed` | tenant, ID, agent, session, trigger, source or created changed |

`Save` re-reads a run a cancel changed under it, and writes again while the
claim holds (up to `run.SaveTries`, 5); the run it returns shows `Cancel`.

## The sweep

```go
sw := run.Sweeper{Runs: runs, Ended: rn.Ended, Expires: expiresFromKeepRules,
	Continue: executeInBackground}
n, err := sw.Sweep(ctx, time.Now(), 100)
```

Marks ERROR (or CANCELLED, if asked to stop) a RUNNING run whose lease ran
out, and a PENDING run not claimed within `run.PendingTimeout` (5 min). `Ended`
ends the run's recording first.

A RUNNING run's lease reaches `run.LeaseSpan` (2 min) ahead of its last
renewal, never past the invocation's deadline plus a minute: the invocation
renews it on a heartbeat (`Runner.Heartbeat`, 30 s) while it goes, a model
turn or a tool call in flight included (`run.Renew`). So a dead invocation
is due for the sweep within about two minutes, not at its deadline, and a
live one, however long its call, is never taken for dead; a beat that finds
the lease lost stops the invocation, since the sweep may have carried the
run on. Until the sweep reaches it, a stopped run says so (`run.WorkAt`:
retrying, `run.Stopped`), never "working".

A RUNNING run that went on from a pause, and whose lease ran out before a
turn acted since, is stored PAUSED on that pause again, with the same restarts:
its answers are still on the run, KIFF gives each held call's outcome again
without sending it twice, and what the run did before the pause stays in what
it reads. What the answers came to is on its record once (`Turn.Recorded`).
What its person refused is kept as soon as the answers are read
(`Run.NotAgain`), and a restart sends no such call.

A call that is sent on, after its person's yes or by a restart, is the one that
went, byte for byte: the turn keeps what each call goes out with where that
isn't what the model wrote (`Turn.Inputs`), such as a message with the line that
an AI wrote it. KIFF refuses any other under its operation ID. The model reads
its own words again.

A run that was cut off and may collect nothing at its restart (its agent was
halted, or its person lost it) says of each held call that nobody knows whether
it went (`runner.ResumeNotCollected`), never that it wasn't sent.

A RUNNING run that never paused, and whose lease ran out before any turn
acted (a model turn, a look-up), sent nothing: its last safe step is its
start. The sweep stores it PAUSED on an empty turn, with the same restarts
(`run.ResumeWaits`, `run.MaxResumes`), and continuing restarts it from its input, what the
owner wrote meanwhile included, its cost and turns counted on from the
run's (`agent.Continue`, the restart branch). Its input is recorded only
if its first start never got to recording it. Past 3 restarts, the run
ends ERROR with `run.NeedsYou`, as a crashed acting run does.

A PENDING run no invocation claimed (a lost dispatch) is dispatched again by
the sweep, once per look, up to `run.MaxResumes` times, its wait pushed out
each time; then it ends ERROR with `run.NeverStarted`, which reads as
`needs_you`. A run queued behind another (`After`) is the queue's.

A RUNNING run whose lease ran out while it held an acting turn is carried on
instead, when `Hold` and `Continue` are set: its recording held, it is stored
PAUSED on that turn, each call without a result a `resume` requirement, with
its restart 5 min, then 20 min, then 1 h away (`run.ResumeWaits`). Continuing
repeats each gateway call by its operation ID, so KIFF gives back its first
outcome, or makes it once if it never got it; an `unknown` outcome is settled
once by KIFF's reconcile (`Runner.Settle`). Past 3 restarts, the run ends ERROR
with `run.NeedsYou`. Its note, `GET …/runs/{run}` and the runs list
(`?state=retrying|needs_you`) say where it stands (`run.Work`).

Such a restart sends only what its turn was going to send. An act beside a
look, a call held back after a refusal or its site's last page, and a message
kept for the run's end are set aside before the turn is stored
(`Agent.setAside`), and stored with what each got back. So the restart leaves
them, the message goes once at the run's end, and the record says of each once
that it wasn't made. A call that takes something out waits for those beside it,
and stands as kept until it goes: the turn is stored again right before.

## Requests sent more than once

`POST /agents/{id}/runs` with `dedup_key` (a door message's id) and `source`
(`email`, `whatsapp`), in the background: the run's ID comes from the key
(`server.RequestRunID`), it is stored PENDING before it is handed on, and the
same key sent again gets that run, never a second one (200; 202 and handed on
again if it is still PENDING).

Streamed (no `background`), `dedup_key` is an app's id for one message, so a
client that falls back to sending again after a stream that failed before its
answer never starts a second run. The same key sent again is answered with
that run's stream from its start, as a start's is: `run`, its recorded
events from index 0 (`event`), then `end`. A run that has stopped is replayed
to its end; one at work is followed as it goes on (as `…/resume?after=0`);
one still PENDING that no invocation took (the first send went away before it
began) is executed by this send. The live text (`delta`) isn't replayed, only
what the run recorded. The same key with another `input` or another
requester is refused: `409 dedup_key_conflict`. With no `dedup_key`, nothing
changes.

A key is scoped by tenant and agent (`RequestRunID` hashes all three): the
same id sent to another tenant's agent, or to another agent, starts that
agent's own run.

A message for a run that's going (`POST …/runs/{run}/messages`) may carry
`dedup_key` too. It's kept with the message (`Steering.Key`): the same key
sent again to that run with the same text is the message it already holds
(202, nothing added, not counted again by the flood guard); with another
text or requester, `409 dedup_key_conflict`. The key is the run's: another
run never sees it. A person's message that answers a card waiting in their
chat (a start with `session_id`, answered in their words) keeps its key on
the card (`Requirement.Key`); the same key sent again is that answer (202
with the run in the background, or the run's stream from event 0), never a
second message or run, and another text is 409. It's looked for among the
agent's latest runs, as the flood guard reads them.

**One run of its person at work in a chat.** With `joins: true`, a member's own
message to a chat where their run is at work goes into that run, as a steer
does, and the answer is that run with `joined: true` (streamed: `run`, then
what it does from there). One written right after their yes is read once what
they approved is handed over (`docs/issues/102-steer.md`). What a run at work can't take (files, `aside`, words
past what it holds) is a run that waits for it (`after`), as a door's is. The
caller says `joins` because a message a run ends without reading is its to send
again. Which run is the chat's is written with the run, in one write
(`run.Runs.CreateInChat`), so of two messages at once one starts it; whether it
is at work is its own record's to say (`run.Run.AtWork`), so one that died
holds nobody. A door's, a schedule's or the service's run is never joined, and
a run that waits on its person is answered as it always was.

`GET /agents/{id}/runs/by-key?dedup_key=<key>` tells a caller whether a key
was already used, before it spends anything on the message (a Coach line, a
flood slot). It reads as the other run reads do (`requester=member:<id>` or
`as=service`; another person's run is not found) and is scoped by tenant and
agent exactly as `RequestRunID` is. It answers:

```json
{"id": "<run id>", "status": "PENDING|RUNNING|PAUSED|COMPLETED|…",
 "session_id": "<session id>", "input_sha256": "<hex>", "steered": false}
```

`input_sha256` is the hex SHA-256 of the message under the key: the run's
input for a start, the message itself for a steer or a written answer. With
`steered: true`, the key named a message steered into that run, or one that
answered its card (found among the agent's latest runs, as the flood guard
reads them), not the start. No run for the key in this tenant and agent, or
not the reader's: `404 run_not_found`. No key, or a longer one than a key
may be: 400.

### One run at a time per door thread

Such a request with a `session_id` whose run from the same `source` is still
at work (PENDING, queued, or RUNNING) waits for it: it's stored PENDING with
`after`, the run it waits for (the end of the thread's queue), is answered 202
and isn't handed on. The sweep looks at it every `run.QueueLook` (1 min):
once the run before it is no longer at work (done, failed, stopped, or paused
for its owner), it's let go (`after` cleared) and `Continue` starts it. So a
thread's messages run in the order they came, one at a time. `Execute` leaves
a queued run alone (`run.ErrQueued`). A person's own message isn't queued.

Two messages that come together can both be queued behind the same run, since
each reads the thread before the other is stored. When that run is done, the
sweep lets only the older go, by when each came and then by ID. The newer then
waits for the older (`after` moves to it). The thread is read from the
source's last 20 runs: on a door busier than that, a message can miss the
thread's run at work and start beside it.

Then, read apart (`Runs.DuePaused`), PAUSED runs due `run.ResolvedGrace`
(1 min) after their last requirement is answered or expires: the sweep calls
`Continue` for each. One still paused is looked at again after 2, 4, 8 …
minutes, up to an hour (`retries`, `retry`). A day after it resolved
(`run.PausedGiveUp`), the sweep claims it, ends its recording and marks it
ERROR.

Last, and read apart too (`Runs.DueAsk`), PAUSED runs that still wait for a held
call's answer: the alert that brings it can be lost, and a hold may last days.
The sweep asks KIFF `run.AskAfter` (5 min) after the pause, then after 10, 20
and 40 minutes more, and then once an hour (`ask`, `asks`), with the agent's own
key, as a continue does. An answer is recorded as its alert would have recorded
it, on every call that waits on that question, and the run goes on at the next
look; "run answered with no alert" is logged. Once KIFF gives no answer three
times in a sweep (`run.AskFailures`), the rest wait for the next one. Where KIFF
refuses the agent's key (401, 403), or the agent or its key is gone here, that's
an answer about this run alone (`run.ErrAskRefused`): it isn't one of the three,
and the run isn't asked about again before its holds have run out. A card's,
an event's or a hand-over's answer is never asked for here. `run.Change` sets
`ask` whenever a run is stored paused on a held call, and takes it away once
none is left. A run that paused under a version that knew no `ask` gets one at
a new copy's first sweep (`run.AskStanding`).

## Listing

```go
runs.List(ctx, "t1", "rae", 20)                              // an agent's, newest first
runs.ListSource(ctx, "t1", run.BySchedule, scheduleID, 20)   // one schedule's
runs.ListTenantPaused(ctx, "t1", run.Mark{}, 100)            // a tenant's PAUSED runs, across its agents
```

`GET /runs/paused?tool=your_step&as=service` serves the last: the caller
tenant's paused runs, newest first, from its own paused list, whatever its
agents' histories, a page at a time. An answer with `next` isn't all of them:
ask again with `after=<next>` until none comes back, since a page can hold few
runs, or none, and still have more behind it (`tool` and `requester` are looked
for in the page's 200 newest, `server.ActiveScanned`). An account with no more than that is one read.
`tool` keeps the runs waiting on a call of that tool; `limit` is 1 to 100
(100 by default); read as the service or as one `requester`, as an agent's
runs are. Another tenant's runs are never in it. A run paused before this list
existed is only in the operators' list until it leaves PAUSED: read it there,
or wait it out, rather than counting on this route for it.

`GET /overview?agents=a,b&runs=20&firings=20&as=service` answers in one ask
what a list of agents is drawn from, for 1 to 50 of the caller tenant's agents
(`server.OverviewAgents`), in the order asked. Each entry of `agents` has:

| Field | Says what this route says alone |
|---|---|
| `runs` | `GET /agents/{id}/runs`, the last `runs` of them (1 to 100, 20 by default) |
| `versions`, `switching` | `GET /agents/{id}/versions` |
| `trial` | `GET /agents/{id}/trial`; left out where none is open |
| `halt` | `GET /agents/{id}/halt` |
| `schedule` | `GET /schedules/{id}` of the schedule with the agent's ID; left out where there's no such schedule |
| `firings` | `GET /schedules/{id}/firings` of that one, the last `firings` of them (1 to 100, 20 by default); left out where there's no such schedule |
| `last_job` | the newest run of `GET /schedules/{id}/runs` that came to a session, or the newest of all where none did; only where `runs` is full and holds none of the schedule's, so a busy chat doesn't hide what came of its job. `unread` too where `runs` hold none and the schedules couldn't be read |
| `unread` | the parts above that couldn't be read: each is left out, and never told as none |

- A name that is no agent of the tenant isn't in the answer.
- An answer stops at 4 MB, and `rest` names the agents left: ask again for
  those until none comes back. The first agent asked for is always answered.
- It's the service's alone (`as=service`), since every run is in it, whoever
  asked for it.
- The trials, the halts, the switches and the schedules are each read once for
  the tenant; the runs, the versions and the firings once for each agent, 40
  reads at a time (`server.OverviewReads`). `last_job` is one read more, for the
  agents that need it.
- A read that isn't in after 5 seconds (`server.OverviewTime`) is `unread`, and
  the rest is answered.

## Storage (DynamoDB)

One table, `pk`/`sk`, TTL on `ttl`, on-demand. Key parts are length-prefixed
(`R|2:t1|32:5c4c…`); `created` and `due` are zero-padded Unix nanoseconds.

| pk | sk | holds |
|---|---|---|
| `R\|tenant\|id` | `M` | the run, without its paused turn |
| `R\|tenant\|id` | `T\|n` | part n of the paused turn (300 KB parts, 3 MB max) |
| `L\|tenant\|agent` | `created\|id` | an agent's runs |
| `O\|tenant\|trigger\|source` | `created\|id` | one source's runs |
| `A` | `created\|tenant\|id` | every run, for operators (`ListAll`) |
| `PA` | `created\|tenant\|id` | PAUSED runs, for operators (`ListPaused`) |
| `PT\|tenant` | `created\|tenant\|id` | a tenant's PAUSED runs (`ListTenantPaused`), kept with `PA` in the same writes |
| `W` | `due\|tenant\|id` | RUNNING and PENDING runs the sweep must look at |
| `WP` | `due\|tenant\|id` | PAUSED runs the sweep must look at |
| `WK` | `ask\|tenant\|id` | PAUSED runs the sweep asks KIFF about |
| `DF\|tenant` | `id` | a file a run delivered (`files.File`), TTL a week past its expiry |
| `DFD` | `expires\|tenant\|id` | delivered files the sweep removes |
| `EX\|tenant` | `id` | a person's data export (`exports.Export`), TTL a week past its expiry |
| `EXD` | `expires\|tenant\|id` | data exports the sweep removes |

An ended run carries a TTL on every item from its `expires`. Local tests:
`DYNAMODB_ENDPOINT=http://localhost:8000 go test ./store/dynamodb/`.
