# Continue on a hold: what #15 delivers

**Issue:** [#15](https://github.com/kiff/agents/issues/15) · **Status:** in progress. Its outside dependency, KIFF's withdraw call and expiry alerts, has shipped.
**PRs:** [#44](https://github.com/kiff/agents/pull/44) (hold IDs), [#45](https://github.com/kiff/agents/pull/45) (Collect), [#49](https://github.com/kiff/agents/pull/49) (runs by hold, answers), [#50](https://github.com/kiff/agents/pull/50) (the alerts handler), [#51](https://github.com/kiff/agents/pull/51) (withdraw), [#52](https://github.com/kiff/agents/pull/52) (expiry in the sweep), [#55](https://github.com/kiff/agents/pull/55) (cancel), [#58](https://github.com/kiff/agents/pull/58) (the continue route)

## What it's for

Step 4. When KIFF holds one of a run's calls, the run pauses
([#12](12-runs.md)). This step lets it continue once the owner answers on the
phone, or once the hold expires, and lets a cancel withdraw what KIFF still
holds. Until it lands, a paused run waits and never continues, and tafs
can't switch over ([kiff/tafs#42](https://github.com/kiff/tafs/issues/42)).

## Delivered

**A held call keeps KIFF's handle on it (#44).** The gateway reports a held
call in its result's `_meta`:

```json
"dev.kiff/call": {
  "state": "held",
  "operation_id": "op-refund-42",
  "exception_id": "exc_123",
  "hold_expires_at": "2026-10-16T09:10:00Z",
  "retry": "same_call"
}
```

`tool/kiff` reads it into `tool.Result.Hold`, and the loop copies it onto the
requirement:

```json
{ "call_id": "toolu_01", "tool": "stripe_refund", "input": {"order": 42},
  "operation": "op-refund-42", "exception": "exc_123",
  "expires": "2026-10-16T09:10:00Z" }
```

- `operation`: the call's `kiff_operation_id`. Repeating the identical call
  with it collects the outcome. For a call the model made without one, it is
  KIFF's own key (`invocation`, `tc-…`), which the gateway accepts in its
  place.
- `exception`: the owner's decision. Alerts name it; withdraw takes it.
- `expires`: when the hold stops waiting. With it, a requirement resolves on
  expiry as well as on an answer.
- Only `state` decides whether a call is held. A hold field in another shape
  is left empty, and an empty expiry fails closed, so the run still pauses.
- Other tools' `_meta` namespaces are never decoded with KIFF's schema.

| Rule | Guarded by |
|---|---|
| a held result's IDs and expiry reach `Hold` | `tool/kiff` `TestListsAndCallsToolsThroughTheGateway` (JSON, SSE) |
| a read result has no `Hold` | the same |
| another namespace's fields don't break a call | the same (`example.com/audit` with a numeric `hold_expires_at`) |
| a hold field in another shape keeps the call held | `TestAHoldStaysHeldWhenAFieldDoesntParse` |
| the loop copies operation, exception and expiry | `agent` `TestAHeldCallPausesTheRun` |

**Collecting a held call's outcome (#45).** `kiff.Collect` is
`Runner.Collect`: for each requirement it repeats the call as the model made
it, with its operation ID.

```json
{"name": "stripe_refund",
 "arguments": {"order": 42, "kiff_operation_id": "op-refund-42"}}
```

The gateway answers by what the owner decided. An approved call is sent once
and its result comes back:

```json
{"content": [{"type": "text", "text": "refunded re_1"}],
 "_meta": {"dev.kiff/call": {"state": "forwarded", "sent": "yes"}}}
```

A refused, expired or withdrawn one comes back refused. Repeating a call
already collected returns the same outcome without sending it again, so a
retry is safe. A call with no final outcome yet is `kiff.ErrNotFinal`, and
the runner puts the run back to PAUSED, its requirement intact and no model
turn taken. `Collect` reads the gateway's `"retry": "same_call"`, which today
it sets for these states:

```json
{"state": "held"}        the owner hasn't answered
{"state": "deciding"}    KIFF is still checking the call
{"state": "forwarding"}  KIFF is still sending it
```

```go
rn := &runner.Runner{Runs: runs, Sessions: sessions, Builder: builder, Collect: kiff.Collect}
r, err := rn.Execute(ctx, "t1", pausedRunID, emit) // collects, then continues
```

**What the model reads (#72, for #69).** The model last saw KIFF hold the
call, and its Card, which the call was outside. A bare tool answer then
reads as KIFF having sent a call it should have held; the first live run's
report told the owner exactly that. So each collected result opens with
what happened, from the answer recorded on the requirement, or with none
recorded (no alert came), from the collected result:

```text
approved   KIFF held this call for the owner, who approved it. KIFF then sent it, once. The tool answered:

           refunded re_1
refused    KIFF held this call for the owner, who refused it. It was not sent.

           KIFF said: …
expired    … the hold expired without an answer. It was not sent.
withdrawn  … it was withdrawn because the run was asked to stop. It was not sent.
```

The owner's decision and the delivery are said apart: the decision from the
answer recorded on the requirement, the delivery from KIFF's state on the
collected result. "Sent once" only when KIFF forwarded it:

```text
approved, refused when sent  … who approved it, but KIFF refused it when it came to send it (its Card may have changed). It was not sent. …
its connection refused it    … who approved it, but its connection refused it before sending anything. It was not sent. …
failed                       … KIFF could not send it, so it was not sent.
unknown                      … KIFF sent it, but the tool's response was lost: whether it took effect is unknown. Don't repeat it; check first.
```

An approved call that wasn't sent also says that the owner's yes went to that
try, and to tell them why before making the call again (`runner.SayWhyFirst`).

A call that wasn't sent, or whose outcome is unknown, is always an error
result.

| Rule | Guarded by |
|---|---|
| each call is repeated with its operation ID and its own arguments | `tool/kiff` `TestCollectRepeatsEachCallByItsOperation` |
| an approved call's result and an expired hold's refusal come back in order | the same |
| `retry: same_call` (held, deciding, forwarding) is `ErrNotFinal`, and nothing is returned | `TestCollectLeavesACallWithNoOutcome` |
| a call made without `kiff_operation_id` is collected by KIFF's `tc-…` key | `TestACallMadeWithoutAnOperationIsCollectedByItsKey` |
| a call still being decided leaves the run paused, no model turn; collected later | `TestACallStillBeingDecidedLeavesTheRunPaused` |
| no operation ID, or a tool the agent lacks, is refused before the gateway | `TestCollectRefuses` |
| held, answered, collected and continued, end to end through the gateway | `TestAHeldRunContinuesThroughTheGateway` |
| a continued held call's result says it was held and approved, before the tool's answer | `runner` `TestAPausedRunContinues` |
| approved, refused, expired, withdrawn, and with no answer recorded: each says what happened; one not sent is an error | `runner` `TestHeldOutcome` |
| end to end through the gateway: approved and sent, approved but KIFF couldn't send it, response lost, expired; "sent once" only when forwarded | `tool/kiff` `TestTheContinuedModelReadsWhatHappened` |

**A run is found by its hold, and KIFF's answer is recorded on it (#49).**
`Runs.ByHold(ctx, tenant, exception)` finds the run that paused on the call
KIFF holds as `exception`, for as long as the run exists: after it ended too.
`run.Answer` records what KIFF answered on that requirement:

```go
r, err := run.Answer(ctx, runs, "t1", "exc_123", "approved", time.Now())
```

```json
{ "call_id": "toolu_01", "tool": "stripe_refund", "operation": "op-refund-42",
  "exception": "exc_123", "expires": "2026-10-16T09:10:00Z",
  "answered": "2026-10-16T09:03:12Z", "answer": "approved" }
```

| Case | Result |
|---|---|
| first answer | recorded (`answered`, `answer`); the requirement is resolved |
| the same answer again, or another | nothing changes |
| the run is no longer paused (went on, ended, swept) | nothing changes, no error |
| no run has paused on that hold yet | `run.ErrNotFound`: the alert must come again |

The run keeps every hold it has paused on, over all its pauses, in
`holds` (`Change` only adds to it). DynamoDB keeps `H|tenant|exception → run
id` for each, written in the run's transaction; all of them take the run's
TTL when it ends, and go when it is deleted.

| Rule | Guarded by |
|---|---|
| found by hold, in its tenant only; gone with the run | `run/runtest` `ARunIsFoundByItsHold` (both stores) |
| an answer is recorded once; before the pause it's `ErrNotFound` | `AnAnswerIsRecordedOnce` |
| an ended or swept run is still found, and an answer changes nothing | `AnAnswerOutlivesTheRunsEnd` |
| a run paused twice is found by both holds; an answer on a running run changes nothing | `ARunPausedTwiceKeepsBothHolds` |
| every hold item, both pauses', takes the run's TTL and is deleted with it | `store/dynamodb` `TestHoldItems` |

**`POST /kiff/alerts`: the handler (#50).** `server/kiffalert.Handler` takes
KIFF's `hold_answered` alert, as KIFF's dispatcher sends it:

```http
POST /kiff/alerts
Content-Type: application/json
KIFF-Signature: t=1760605800,v1=626c49dffc5af165d8bf32513062d95528a2cf37b7904511c5e5bdedaa803211

{"schema_version":"1","tenant_id":"kiff-acct-1","outcome":"hold_answered",
 "hold":{"id":"exc_1","status":"approved"},"event_id":"evt_1","decided_at":"2026-10-16T09:03:12Z"}
```

`v1` is the hex HMAC-SHA256 of `"<t>.<body>"` with the alert target's secret;
`t` must be within 5 minutes. It records the answer (`run.Answer`), and when
the paused run waits for nothing more, calls `Continue`.

```go
h := &kiffalert.Handler{
	Accounts: accounts, // KIFF account -> tenant here, and the target's secret
	Runs:     runs,
	Continue: func(ctx context.Context, tenant, runID string) error { /* execute in the background */ },
}
mux.Handle("POST /kiff/alerts", h) // its own URL: KIFF can't sign with AWS
```

KIFF delivers again until it gets a 2xx:

| Response | When |
|---|---|
| 200 | answer recorded (or nothing to record it on: the run went on or ended; a repeat); another outcome, ignored |
| 404 | no run has paused on that hold yet, and `decided_at` is under 10 min old (`PauseWindow`): deliver again |
| 200 | no run has paused on it, and `decided_at` is older, missing or unreadable: not ours (another client on the account, a removed agent's run); logged |
| 401 | no signature, a wrong one, too old or new, an unknown account, an account with no secret; one body for all, `the alert doesn't check` |
| 503 | the account couldn't be read, or continuing the run failed (the answer stays recorded) |
| 400, 405, 413 | not a KIFF alert, not POST, body over 64 KB |

| Rule | Guarded by |
|---|---|
| each answer recorded; the run continues once all are, not before | `server/kiffalert` `TestAnswersAreRecordedAndTheRunContinuesOnceAllAre` |
| what doesn't check is 401, one body for all, and records nothing | `TestAnAlertThatDoesntCheckIsRefused` |
| KIFF's own signature checks, byte for byte | `TestKIFFsOwnSignatureChecks` (vector from `alert.SignatureHeader`) |
| an account with no secret is refused | `TestAnAccountWithNoSecretIsRefused` |
| 404 before the pause while recent; 200 once older or with no time, so KIFF never switches the target off; 200 for a run that went on | `TestTheStatusSaysWhetherKIFFShouldDeliverAgain` |
| a failed continue is 503, then continued on redelivery | `TestAFailedContinueIsDeliveredAgain` |

On Lambda it runs as its own function, `cmd/kiffalerts`, behind a URL with no
IAM auth that serves this route only. `Accounts` reads Secrets Manager. It
sets no `Continue`, so it only records the answer: the function anyone can
post to holds no power to execute anything, and the sweep continues the run
about a minute later (#13: [KIFF's alerts](13-server.md#kiffs-alerts)).
`TestWithoutContinueTheSweepContinues` covers the handler without one.

**A hand-over in the person's Chrome: `POST /planque/hands`.** planque's
`browse_hand_result` answering `"waiting"` (its structured answer's `state`,
for a hand-over id of `[A-Za-z0-9._-]`) pauses the run as a held call does,
on the exception `planque:<hand>`, for at most `kiff.HandWait` (30 minutes,
as long as planque keeps a hand-over open). Only that tool's answer, on a
call that went, pauses so; never a trial's. KIFF never answers it: its
alerts naming a `planque:` hold, the continue's ask, and the withdraw all
leave it to planque. planque's note answers it, signed by planque's own KMS
key (never its Chrome step key) and handed on by tafs cloud unchanged:

```
POST /planque/hands
Planque-Signature: <ECDSA P-256 over "planque/hand_answered/v1" ‖ 0x00 ‖ body: raw r‖s, base64url, 86 characters>

{"answer":"done","at":"2026-12-09T20:30:00Z","hand":"hnd_4kq7","run":"run_9f2c","tenant":"t1"}
```

`server/planquehand.Handler` checks the signature against the one or two
pinned keys first, then the body (exactly these five fields, canonical,
`answer` one of done, skipped, expired and unknown), then `at` within 5 minutes,
and only then looks up the pause: the run paused on that hand-over in that
tenant must be the run the note names. It records the answer as
`planque:done`, `planque:skipped`, `planque:expired` or `planque:unknown`
(never words the runner reads as a refusal), once. On `unknown`, a step
sent whose end planque can't tell, the run reads planque again at once,
as on done and skipped, and never says the step expired. A run left waiting for nothing more is
named, `{"run":{"id","agent","tenant"}}`, for tafs cloud to continue through
the API. Collected, done or skipped reads planque's answer again as the
operation `<op>.answered`, and so does a half hour with no note (one lost
on its way: planque keeps the person's answer, or says expired); planque's
note saying expired tells the model the hand-over expired, unread. A cancel
records `planque:withdrawn`.

| Answer | When |
|---|---|
| 200 `{"run":…}` | answered, and the run waits for nothing more |
| 200, no body | answered and still waiting; answered already; the run went on; no pause 2 minutes after `at` |
| 404 `no run has paused on this hold yet` | no pause yet, within 2 minutes of `at`: send it again |
| 401 `{"error":"hand_signature"}`, `{"error":"hand_stale"}` | no pinned key signed it under the label; `at` over 5 minutes off |
| 400 `{"error":"hand_shape"}` | not a note |
| 409 `{"error":"hand_other_run"}` | another run is paused on the hand-over: final |
| 413 `{"error":"hand_too_large"}` | over 2,048 bytes |

`cmd/kiffalerts` serves it beside `/kiff/alerts` once `PLANQUE_HAND_KEYS`
holds planque's public key(s); unset, the route is 404.

| Rule | Guarded by |
|---|---|
| planque's own signature checks, byte for byte | `server/planquehand` `TestTheSharedVectorChecks` (made with planque's `stepkey.SignBody`) |
| the signature is checked before any pause is looked up | `TestTheSignatureIsCheckedBeforeAnyPauseIsLookedUp` |
| an unpinned key, another label, DER, padding, a non-canonical body, an unknown field, another answer, a stale or future `at`: refused, nothing recorded | `TestEveryRefusalRecordsNothing` |
| another tenant's pause is not found; another run's is 409 | `TestANoteForAnotherTenantsPauseIsNotFound`, `TestANoteNamingAnotherRunIsRefused` |
| a note answers once | `TestASecondAnswerChangesNothing` |
| only browse_hand_result's waiting pauses, for 30 minutes | `tool/kiff` `TestAWaitingHandOverPausesTheRun`, `TestOnlyAWaitingHandOverPauses` |
| collected as a new operation, and read once at the half hour with no note; expired is never read again | `TestADoneHandOverIsReadAgainAsANewOperation`, `TestAHandOverWithNoNoteIsReadOnceAtItsEnd`, `TestAnExpiredHandOverIsNotReadAgain` |
| KIFF never answers a hand-over | `server/kiffalert` `TestAKIFFAlertNeverAnswersAHandOver`, `server` `TestAContinueNeverTakesKIFFsAnswerForAHandOver`, `tool/kiff` `TestKIFFsAnswersNeverAnswerAHandOver`, `TestWithdrawingAHandOverAsksNoOne` |
| the route is off with no key, and exact | `cmd/kiffalerts` `TestSetupNeedsItsConfiguration`, `TestOnlyTheAlertsAndTheHandsAreServed` |

**The sweep continues a resolved run (#52).** A PAUSED run is due one
minute (`run.ResolvedGrace`) after its last requirement is answered or
expires. The sweep continues it then, in case no alert did: KIFF's expiry
alert was lost, or the alert's own continue failed.

```go
sw := run.Sweeper{Runs: runs, Ended: rn.Ended, Expires: keep,
	Continue: func(ctx context.Context, tenant, id string) error {
		return invokeAsync(ctx, tenant, id) // Execute in the background
	}}
n, err := sw.Sweep(ctx, time.Now(), 100) // marked or continued
```

```text
requirement c1  expires 09:10            c2  answered 09:04
run due         09:11  (latest resolution + 1 min)
sweep 09:12     retries 1, retry 09:14; Continue("t1", run)
still paused    looked at again 09:14, 09:18, 09:26 … then hourly
```

- Paused runs are a queue of their own (`Runs.DuePaused`). Each sweep reads
  up to `limit` RUNNING and PENDING runs first, then up to `limit` paused
  ones, so paused runs never hold up crash recovery.
- Before each continue the sweep stores `retries` and `retry`: the next look
  waits 2, 4, 8 … minutes, up to an hour (`run.MaxRetryWait`). That's about
  30 looks a day for a run that stays paused (KIFF says not final, its agent
  is gone). It backs off with `Continue` nil too. A new pause starts from
  zero; a pause after a failed collect keeps it.
- A requirement with no expiry and no answer keeps its run off the sweep:
  only an answer resolves it.
- A day after it resolved (`run.PausedGiveUp`), a run still paused is
  claimed by the sweep (`run.SweepClaim`), its recording is ended, and it is
  marked ERROR, `"it could not continue once KIFF resolved its held calls"`
  (`run.CouldNotContinue`), or CANCELLED if it was asked to stop. The claim
  is a compare-and-set on the run the sweep read, so a continue that claimed
  it first wins, and its recording is never ended under it.
- A continue that KIFF's gateway refuses at `initialize` with a 401 ("a
  valid agent key is required": the taf was removed, or its key revoked,
  while a call was held) ends the run at once, the same way: its recording
  ended, ERROR, `run.CouldNotContinue`. The key won't come back, so the
  sweep's 30 or so looks would each be refused. `tool/kiff`'s `HTTPError`
  says so as `tool.ErrKeyRefused`, so the runner names no adapter. Any other
  failure to connect leaves the run PAUSED for the sweep, as before.

| Rule | Guarded by |
|---|---|
| due at the latest answer or expiry plus the grace, or at `retry` once later; never, with an open requirement that doesn't expire | `run` `TestDue` |
| the sweep continues a resolved paused run, then backs off (2, 4 … min); a failed continue is an error; a day later ERROR, recording ended | `runtest` `SweepContinuesAResolvedPausedRun` (memory, DynamoDB) |
| more resolved paused runs than `limit` don't stop a lost lease or an unclaimed run being marked; they back off with no `Continue` | `runtest` `PausedRunsNeverHoldUpCrashRecovery` |
| a continue that claims the run before the give-up wins; no recording ended | `runtest` `AGiveUpNeverEndsAContinuedRun` |
| a pause after a failed collect keeps the backoff; a new held call resets it | `runner` `TestANewPauseResetsTheSweepsBackoff` |
| an expired hold, swept: collected, continued, COMPLETED; KIFF down for a day: ERROR | `runner` `TestTheSweepContinuesARunWhoseHoldExpired` |
| a continue whose agent's key KIFF refuses at `initialize`: ERROR `run.CouldNotContinue` at once, recording ended, due no more; another failure to connect stays PAUSED | `runner` `TestAPausedRunWhoseKeyIsGoneEnds` |
| only a 401 to `initialize` is `tool.ErrKeyRefused`, through a real refused key too | `tool/kiff` `TestOnlyAKeyRefusedAtInitializeIsErrKeyRefused`, `TestTheKeyStaysOutOfErrors` |

**Cancelling a paused run (#55).** `POST /agents/{id}/runs/{run_id}/cancel`
on a PAUSED run sets `cancel` first, then withdraws each held call in KIFF,
records what became of it, and hands the run to `Background`. The run is
claimed, collects the outcomes (a withdrawn call comes back refused; one
KIFF had already sent, its result) and ends CANCELLED at its first
checkpoint. `cancel` comes first because each withdrawal makes KIFF send an
`invalidated` alert, which may continue the run before the cancel returns; a
paused run with `cancel` set can only end CANCELLED.

```http
POST /agents/rae/runs/5c4c…/cancel

200 {"id":"5c4c…","status":"PAUSED","cancel_requested":true,
     "requirements":[{"call_id":"toolu_01","exception":"exc_123","answer":"invalidated",…}]}
```

```go
srv := &server.Server{ /* … */
	Withdraw: kiff.Withdrawer(agents, secrets, http.DefaultClient, kiff.APIURL), // the run's agent's own key
}
```

| Case | Answer |
|---|---|
| every held call withdrawn or already answered | 200, `cancel_requested`; each requirement's `answer` is `invalidated` or KIFF's status |
| no `Withdraw` set, or a held call with no `exception` | 409, nothing withdrawn |
| KIFF fails | 500; `cancel` is already recorded, and so is each call withdrawn before the failure; repeat the cancel to withdraw the rest |
| KIFF doesn't know a hold for the agent's key (404: purged, or `key_ref` now names another KIFF agent) | nothing to withdraw: carries on, and that requirement waits for KIFF's own answer |
| `Background` fails | 200; the sweep continues the run (#52) |

`DELETE /agents/{id}` withdraws every held call of the agent's paused runs
first, while the agent (and its key) is still there. A hold KIFF doesn't
know is nothing to withdraw. If KIFF fails, none of the agent's runs are
deleted (500); repeat it.

**The withdraw client (#51):** `kiff.Withdraw(ctx, hc, kiff.APIURL, key, exception)`.

```http
POST https://api.kiff.dev/v1/me/holds/exc_123/withdraw
Authorization: Bearer <the agent's KIFF key>
```

| KIFF answers | `Withdraw` returns |
|---|---|
| 200 (and 200 again on a repeat) | `Withdrawal{Withdrawn: true, Status: "invalidated"}` |
| 409 `already_answered`, with `hold.status` | `Withdrawal{Withdrawn: false, Status: "approved"}` (or refused, expired): what KIFF did |
| 409 with another `error`, or no status | an error: KIFF didn't say what became of the call ([#54](https://github.com/kiff/agents/pull/54)) |
| 404 | `kiff.ErrNoHold` |
| anything else | an error, never carrying the key |

Guarded by `tool/kiff` `TestWithdrawAHeldCall`,
`TestACallAlreadyAnsweredIsNotWithdrawn`, `TestWithdrawFailures`.

| Rule | Guarded by |
|---|---|
| a paused run's calls are withdrawn, answers recorded, `cancel` set, the run handed on | `server` `TestCancelAPausedRunWithdrawsItsHeldCalls` |
| no `Withdraw` or no exception ID: 409, nothing recorded; KIFF failing partway: 500, `cancel` recorded; `Background` failing: still 200 | `TestCancelAPausedRunNeedsKIFF` |
| `cancel` is stored before the first withdrawal, so KIFF's alert finds it | `TestACancelIsRecordedBeforeItsWithdrawals` |
| a hold KIFF doesn't know blocks neither the cancel nor the agent's removal | `TestAHoldKIFFDoesntKnowIsNothingToWithdraw` |
| removing an agent withdraws first, with the agent still there; KIFF failing deletes nothing | `TestDeleteAgentWithdrawsItsHeldCalls` |
| `Withdrawer` uses the run's agent's own key; `ErrNoHold` is nothing to withdraw | `tool/kiff` `TestWithdrawerUsesTheRunsAgentsKey` |

**`POST /agents/{id}/runs/{run_id}/continue` (#58).** Continues a PAUSED
run once KIFF has resolved every held call: for a caller that learns of the
answer itself, or doesn't want to wait for the alert or the sweep.

```http
POST /agents/rae/runs/5c4c…/continue          (no body: streams, like a start)
event: run    {"id":"5c4c…","status":"PAUSED",…}
event: delta  {"kind":"text","text":"Refunded order 42."}
event: end    {"id":"5c4c…","status":"COMPLETED",…}

POST /agents/rae/runs/5c4c…/continue  {"background": true}
202 {"id":"5c4c…","status":"PAUSED",…}
```

| Case | Answer |
|---|---|
| PAUSED, every requirement answered or expired | the stream, or 202 with `background` |
| PAUSED, a requirement still waits | 409 `the run still waits for KIFF to resolve its held calls` |
| not PAUSED (it went on, ended, or is running) | 409 `the run isn't paused: read it` |
| `background` and the hand-off fails | 500; the run stays PAUSED and the sweep continues it |
| no `Runner` | 404: the route isn't served |

The stream carries only what the run records after the pause; what came
before, the caller has (`resume?after=0` replays it). An answer is never
taken from the request: only KIFF resolves a requirement. The run is claimed once, so a continue racing an alert's or the
sweep's executes it once; a held call is never collected twice. A repeat of
the same KIFF alert is 200 at `/kiff/alerts` (#50); a repeat here is 409, and
the caller reads the run.

| Rule | Guarded by |
|---|---|
| waits for KIFF: 409; resolved: streamed to COMPLETED, without the events recorded before the pause; then 409; running: 409; no `Runner`: 404 | `server` `TestContinueAPausedRun` |
| `background`: 202, handed on and not run here; a failed hand-off is 500 and leaves it PAUSED; no dispatcher: 503; unknown fields: 400 | `TestContinueInTheBackground` |

## Still to deliver

Nothing in code. What's left is the deploy ([#13](13-server.md)), and an
end-to-end check there: a real hold, answered on the phone, continued on
Lambda.

## What KIFF now offers

- **Withdraw:** `POST /v1/me/holds/{exception_id}/withdraw`, with the
  agent's own key. 200 for the agent's own held call, and again for a
  repeat (no second alert). An approved call not yet collected is withdrawn
  too, and nothing is sent. 409 `already_answered` for a call already sent,
  refused or expired. 404 for another agent's call. A withdrawn call stays
  withdrawn on retry.
- **Expiry is told as it happens.** KIFF sweeps every minute and tells the
  alert targets once per expired hold, as `hold_answered` with
  `hold.status` `expired`. A withdrawn hold is told the same way, with
  status `invalidated`. So `/kiff/alerts` sees one event kind, and reads the
  status.
- Holds expire after the Card's hold expiry: 10 minutes by default, 1 minute
  to 7 days. Expiry means refused.

## What's ready for it

| Needs | State |
|---|---|
| `Requirement` with `Operation`, `Exception`, `Expires`, `Answered` | Built; filled from the gateway (#44) |
| Requirements fail closed when they carry no expiry | Built (#32) |
| `Runner.Collect` hook, and pausing again when it fails | Built (#36) |
| A run cancelled while held ends CANCELLED once resolved | Built (#36, #38) |
| Withdraw and expiry alerts in KIFF | Shipped in KIFF |
| Signed HMAC alerts, alert targets | Exist in KIFF |

## Which IDs a requirement stores

Both (#44). The outcome is collected by `operation` (the gateway's
`kiff_operation_id`); alerts and withdraw go by `exception`. ARCHITECTURE.md says so.
