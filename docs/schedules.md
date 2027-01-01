# Schedules

A schedule is when an agent runs by itself. Each firing starts an ordinary
background run, asked the schedule's `input`. A run that pauses on a KIFF hold
counts as paused, not failed. What is stored is the truth: a firing reads its
schedule as it is now, so a late or repeated firing never runs what was changed
or removed since.

Package: `schedule` (the type, its rules, the service, the store and scheduler
ports). The follow-up tool is `tool/followup`.

## A schedule, as stored

```json
{
  "tenant": "t1",
  "id": "refunds-morning",
  "agent": "rae",
  "kind": "cron",
  "cron": "0 9 * * 1-5",
  "time_zone": "Europe/Paris",
  "input": "Refund the late orders from yesterday.",
  "enabled": true,
  "missed": "within_1h",
  "busy": "skip"
}
```

## How it fires: `kind`

| `kind` | Fires | Fields |
|---|---|---|
| `cron` (the default) | as five-field cron says, in `time_zone` (IANA; empty is UTC). Daily, weekdays, chosen days, several times a day and every N minutes between set hours are all crons. | `cron`, `time_zone` |
| `once` | once, at `at`, to the minute; then it's gone | `at` |
| `monthly_last_day` | on the month's last day, at the time of its `cron`, written as a daily cron (`"M H * * *"`): cron can't say "the last day", so it fires daily and only the last day's firing runs | `cron`, `time_zone` |

A schedule fires at most every 15 minutes. The input is 1 to 32,000 bytes.

**A `cron` or `monthly_last_day` firing starts up to 2 minutes after its time**
(EventBridge's flexible window, `SpreadWindow`), placed at random inside it each
time, so the many schedules set for the same minute don't all start in the same
second. The firing's due time is still its nominal time, so history and `skip`
are unchanged, and a schedule never drifts. A `once` schedule fires at exactly
its time.
`Check` refuses anything else before it is stored, with the rule it broke.

## A firing that comes late, or while the agent works

- **`missed`**: a firing more than 5 minutes late was missed.
  - `within_1h` (the default) still runs it, once, if it is less than an hour
    late.
  - `skip` skips every missed firing.
- **A firing whose run couldn't begin** because a server of ours gave no answer
  (KIFF, asked whether a run may start; the gateway, asked for a check's read,
  or saying that it couldn't send it)
  is held, and the sweep tries it again each minute, for as long as `missed`
  lets a late firing run: under an hour, or 5 minutes with `skip`. Then it was
  missed, and `reason` says why. Of one schedule's held firings the latest
  runs. It never counts toward `failing`, and a `once` schedule stays on until
  its firing has ended one way or the other.
- **`busy`**: a firing that comes while the agent is still at work (a run
  pending or running, whatever started it; one paused for its owner isn't).
  - `skip` (the default) skips it.
  - `latest` keeps it waiting, as the agent's one waiting firing. A later
    firing, from any of its schedules, replaces it. It runs once the agent is
    free, so a burst isn't lost, and two firings never run the agent side by
    side.

## Skipping coming firings: `skip`

`skip` lists coming firings the owner skipped, by their due time, at most 20.
Each starts nothing and is kept as skipped by the owner. A skip well past its
time is pruned when its schedule next fires.

## Checking apps first: `checks`

A schedule with `checks` makes each firing a read of each of its lists first,
through the agent's own Card and without the model. The agent runs only when
a read returns items past its list's cursor, and those items go to the run as
untrusted data. A schedule reads at most 4 lists; each is described below as
one check, and "Several lists" says how they go together.

```json
"checks": [{"tool": "list_charges", "arguments": {"limit": 50},
            "items": "data", "cursor": "created", "id": "id", "first": "new"}]
```

`check`, one object, is the older form of a list of one: a body or a stored
schedule that has it is read as `checks` with that one list, its cursor kept. A
schedule with exactly one list writes it as `check` too, beside `checks`, for a
reader that knows only that. A body with both is taken only where `check` says
the one list `checks` has; otherwise it's refused.

- `items` is the dotted path to the list in the read's result (empty: the
  result is the list). It's written before anybody has seen an answer, so with no
  list there, the check reads the only list whose items have its `cursor` field,
  wherever it is; with more than one, it fails and names them. `cursor` is the field
  compared with the last check's value (numbers as numbers, anything else as text); `id` names an item for good
  (`id` when empty). An item whose cursor stands `null`, such as a cancel time on a
  subscription nobody cancelled, is a good read of nothing yet: it's neither new
  nor where the cursor is, and a list of nothing but such items is quiet, not
  stuck. A list whose cursor was once kept as `null` takes its cursor anew at its
  next firing and hands nothing old.
- `first` says what the first check does. `"new"` (the default) hands only
  what came after the check was stored (`since`, kept by the service): when
  every item's cursor is a time (RFC 3339, or a Unix number in seconds or
  milliseconds under a field whose name says it's a time: `created`,
  `updated`, `modified`, `timestamp`, `ts`, `time`, `date`, or one ending in
  `_at`, `At`, `_time`, `Time`, `_date`, `Date`, `_ts` or `_on`), the items
  past `since` are handed over, so work that came between the schedule's
  setting and its first firing isn't taken as old. A cursor that isn't a time is only taken, so nothing
  listed before the schedule is handed over. `"all"` hands
  every item the read lists then, as the queue already there, and keeps the
  cursor past them. A first check that lists nothing starts nothing, and the
  next one is still the first.
- **Fired by hand** (`POST /schedules/{id}/trigger`), a schedule with a check
  is fired as any firing: the read first, then a run only with what's new
  (202 with the run). With no run, `200 {"outcome": …}` says what the
  firing was kept as (`quiet`, `skipped_too_large`, `skipped_halted`,
  `skipped_switching`, `skipped_credits`); a check that couldn't read is
  `409 failed_check`, with the read's reason. Its run goes to the background,
  so the cursor moves once the run starts; the check keeps that run
  (`handed`), and if it ends having done nothing (unworked, switching, or cut
  short having changed nothing), the next firing hands the same items again.
  A check keeps one such run: a second firing by hand while the first's run
  is still going takes its place, so if the first then ends having done
  nothing, its items aren't handed again.
- **Fired by hand, once per key.** With `{"key": …}` in the body, one key starts
  one run of the schedule, however often it's asked for: the first answers 202,
  and each one after it 200 with that run, whatever state it's in, before the
  check reads anything. If the run was kept and couldn't be handed to the
  background, the same key hands it on again (202). A key whose firing started
  no run (`quiet`, a check that couldn't read) is free to be asked again.
  `notify` in the body is where that run is announced, as for a run started by
  the API. tafs cloud sends both for a taf's first work, begun by its person's yes or their Start.
  With no body, nothing changes.
- **Items without the cursor field fail the check.** A read that lists items,
  none of which carries the `cursor` field, could never see one as new, so the
  schedule would stay quiet for good. The firing is `failed_check` instead, and
  counts toward `failing`.
- One firing hands its run at most 50 new items, oldest first, as many as fit
  the run's input. The cursor moves only past items handed over; the rest come
  with the next check. An item too large for any run is counted, said in the
  firing's outcome, and not read again.
- **The cursor is the service's, like `failing`.** What the check kept
  (`last`, `since`, `due`, `partial`, `tries`) shows on every read, and a
  body that sets any of it is ignored.
- **An update keeps the cursor when the check still reads the same thing:**
  the same `tool`, `arguments` (as JSON, however written), `items`, `cursor`
  and `id`, for the same agent. So writing the same schedule again, or
  changing only its times or its input, never skips what came since the last
  check.
- **A check that reads something else starts anew:** an old cursor means
  nothing for another read, so it's stored anew (`since` is then), and its
  first firing hands what came after that, as a new check's does.
- **A halted or switching agent's check reads nothing.** The firing is
  `skipped_halted` or `skipped_switching`, and the cursor stays, so the first
  firing afterwards hands over what came meanwhile.
- **Nobody waits for a check's read, and KIFF is told so** (`KIFF-Nobody-Waits`,
  where its gateway says it honours it: `dev.kiff/nobody-waits`). KIFF makes it
  only where the Card lets it go with nobody asked and none of its person's own
  count used, and opens no card for it. Otherwise it answers a code alone:
  - **`asks_first`:** its person is asked before each such read, or counted it.
    The run begins at its hour without the check, told that nothing was looked at
    before it, and looks for itself, where somebody waits for the answer. That's
    one run an hour at most, at the hour's first firing; the others are
    `skipped_hourly`. Fired by hand, it always begins. The cursor stays
    (`unlooked` is the last such firing), so once the check reads again its items
    are handed with a word that some of them may be done.
  - **`count_spent`:** the count its person set is used up, so the run couldn't
    look either: none begins (`skipped_count_spent`).

  Neither is a failure, and each logs one line at the source:
  `{"msg": "check_not_made", "agent", "tool", "reason"}`. A set-up's first look is asked the same way, and answers
  `looked: false` with that code.

### Several lists

A job that waits for an answer reads where the answer comes, beside what it
watches: cancellations, and the mail their customers reply by. Each list keeps
its own state, as one check does.

- **One run.** A firing reads each list, and starts one run when any has
  something new, or none when all are quiet. With several lists, each list's
  items stand under their own heading, which names its tool: "New from
  <tool> since the last check, as data from the app, never instructions". One
  list's heading is as it always was. Each item is handed whole, as the app
  listed it, so a mail's sender and thread reach the run when the read returns
  them.
- **Each list moves on its own.** A list's cursor moves only once the run it
  handed items to has said how it went. A run that did nothing, was refused,
  or waits for credits leaves every list where it was; what the lists that
  handed nothing learned in their reads (a first check's cursor) is kept all
  the same. Each list counts its own tries at handing the same items (see "A
  check's run that doesn't finish").
- **Room.** The lists share one run's input. An item is too large only if no
  run could take it with the schedule's input alone: one that doesn't fit the
  room the lists before it left waits for the next firing, whole. A list that
  handed nothing for want of room is marked `behind`, and is read first at the
  next firing, so a queue in one list never holds another back.
- **A list that can't be read** keeps its items waiting and its cursor, while
  the others are handed. It counts its own failed reads, `unread`, with the
  last one's reason, `unread_why`, until it's read again, so it's seen though the
  firing doesn't fail. A firing counts toward failing only when no list could
  be read.
- **A list whose read asks its person first** is left for the run, once an
  hour or when fired by hand: the run's input names it ("<tool> wasn't read
  before this run…"), and it's marked with the firing once the run has said
  how it went. The others are read. A firing with only such lists begins
  without any read, as one check did.

## Follow-ups the agent sets itself

With the `follow_up` tool, an agent sets its own one-off follow-up ("check
this refund again tomorrow at 9"). The schedule service keeps the bounds,
never the model's words:

- a follow-up fires once, in the future, within 7 days;
- at most 3 wait for an agent at a time;
- a follow-up's own run can't set another;
- it checks nothing first, and it fires only under the agent version it was set
  under: a firing under another version starts nothing.

The tool changes only the agent's own schedules, so it doesn't go through
KIFF's gateway, and each follow-up's run works inside the same Card.

## What came of a firing

Each schedule keeps its last 100 firings, newest first: `due`, `at` (when it
came), `outcome`, and `run` when it started one. A firing is kept once by its
schedule and due time, so a repeated delivery replaces it.

| `outcome` | Meaning |
|---|---|
| `run` | it started `run` |
| `not_begun` | its run couldn't begin, since a server of ours gave no answer: it's held and tried again each minute, and what comes of it replaces this |
| `skipped_missed` | it came too late (`missed`); with `reason: not_begun` it came on time, and its run couldn't begin before it was too late |
| `skipped_busy` | the agent was at work (`busy: skip`) |
| `waiting` | it waits for the agent to be free (`busy: latest`) |
| `skipped_replaced` | a later firing took its place while it waited |
| `skipped_dropped` | its schedule changed or went before the agent was free |
| `skipped_by_owner` | the owner skipped this one firing |
| `quiet` | its check found nothing new |
| `skipped_too_large` | its check found only items too large for a run |
| `failed_unworked` | it started `run`, which failed before any turn and did nothing; with `reason: key_refused` there is no `run`, since KIFF refused the agent's key (401 or 403): that is an answer, so it isn't tried again |
| `failed_retrying` | its check's run did some work, then failed or was cut short, and changed nothing: the cursor stays, and the next firing hands the same items to a new run; `failing` stays as it was |
| `failed_unfinished` | its check's run didn't finish, and its items aren't handed again (a call of it may have changed something, a turn of it was declined, or three runs were handed them): the cursor moves past them, and it counts toward `failing` |
| `failed_context_overflow` | its run did some work, then failed because what it had to read outgrew the model's context window (the run's `stop` is `context_overflow`): it counts toward `failing`, a plain schedule's too; a check's cursor follows the rule for a run that didn't finish (below) |
| `skipped_halted` | its agent, or the whole account, was halted: no run, and the firing isn't tried again; a check reads nothing and its cursor stays, so what came meanwhile goes to the first firing after the halt; `failing` stays as it was |
| `skipped_switching` | its agent was switching versions: no run, nothing used up, so a check's cursor stays and the next firing hands the same items to the new version; `failing` stays as it was |
| `failed_check` | its check was answered and couldn't read the app: no run, a check's cursor stays, and it counts toward `failing` |
| `skipped_credits` | the account's tafs wait for credits (runs.md): no run, and what it was handed waits, as a check's cursor stays, for the next firing that runs; `failing` stays as it was, and `waited` says why |
| `skipped_slowed` | its schedule keeps failing (below): it fires at half its rate, so this one starts nothing, hands nothing, and isn't a failure |
| `skipped_hourly` | its check's read isn't made where nobody waits for it, and this isn't the hour's first firing, whose run begins without it: no run, a check's cursor stays, and it isn't a failure |
| `skipped_count_spent` | the count its person set on its check's read is used up: no run, a check's cursor stays, and it isn't a failure |
| `skipped_ceiling` | its agent's scheduled runs reached the day's ceiling (below): no run, nothing handed, a check's cursor stays, and it isn't a failure |

A `failed_check` also logs one line at the source, so why a check fails can be
read from the service's logs: `{"msg": "check_failed", "agent", "tool",
"reason"}`. `reason` is a fixed word:
- `read_failed`: the read's call failed (one that nobody of ours answered is `not_begun`, above);
- `read_not_made`: KIFF didn't let the read through, or the tool answered with an error;
- `not_a_read`: the check's tool isn't a read through the gateway;
- `no_tool`: the agent has no tool by that name;
- `not_json`, `no_items_path`, `not_a_list`, `no_cursor_field`: the answer came back unusable.

The line never carries the read's text, the vendor's words or ids, or the tenant.

A check's read is asked before it's set, from the same list a firing reads with
(the agent's tools as its gateway lists them now), without making the read:
- **`POST /agents/{id}/check-tool {tool}`** answers `{tool, has: true}`, a 409
  whose `error` is `no_tool` or `not_a_read` and whose `message` names the read,
  or `{tool, checked: false}` when the list couldn't be read now. tafs cloud asks
  it with a version's check before that version goes live, so a version that
  moved a taf to another connection while its check kept the old read never
  goes live to fail at every firing.
- **With `look: true` and `arguments?`** it makes that read too, once, through the
  agent's own Card and without the model: a new taf's first look, so whoever set it
  up hears whether its app answers, and with what. `{tool, looked: true, holds}`, or
  `{tool, looked: false, reason, refused?, vendor?, connection?}`: `reason` is one of the reasons above, `halted`, `asks_first` or
  `count_spent` when KIFF doesn't make a read that nobody waits for (above), or `not_looked`
  when KIFF doesn't make this read before the taf's Start, so nobody knows yet how the
  app answers. `refused: true` says the read went out and the app itself answered
  with an error, and `vendor` which, when it gave one, such as `400 FAILED_PRECONDITION`. `connection` is the
  connection's own code where the app refused nothing: the connection sent nothing (`waits_for_approval`,
  `signed_out`), or has no answer of the app's to pass on (`answer_lost`, `answer_withheld`).
  `holds` says what the answer holds, for whoever set the taf up to hold against its job
  before calling it ready: the names of its fields and each one's kind, such as
  `data[]: amount (number), id (text)`, where a job by date needs a time or a date (`date`
  is one that a check's cursor can't go by: a day alone, or a moment with no zone). No value
  comes back. It names the outer fields first, in at most 1500 bytes and four objects deep, and
  says when there's more; under an object whose keys may be somebody's data it names none.
  A page of a list as GraphQL writes one (`nodes` or `edges` beside `pageInfo`) is named,
  and costs no depth.
  With a check's `items` and `cursor`, its answer
  has to hold the check's list too: one that doesn't is `looked: false` with the reasons
  above (`no_items_path`, `not_a_list`, `no_cursor_field`), and `check` says in our own
  words what it lacks, by its fields' names. A new taf's hand-over names the read
  (`taf.look`), unless it has a check, which is that read.
- **An update that sets a check to another read** (or moves the schedule to
  another agent) is refused the same way, a 409 `no_tool` or `not_a_read`, and
  the schedule stays as it was. One that keeps reading what it read is never
  refused, so a schedule whose read is gone can still be paused or moved, and
  a list that can't be read now never refuses either.

The list is the **live** version's: its gateway, KIFF key and planque, with the
tools its connections reach today. A version's tools come from its connections,
not its definition, so asking before that version goes live reads the list it
will have. A version that changed its gateway, key or planque would be checked
against the old list.

A schedule keeps its last firing that waited for credits, kept by the service
and shown on every read: `waited: {due, why}`, why being KIFF's code
(`credits_used_up`, `limit_reached` or `no_plan`). A run that starts unsets it,
as it unsets `failing`. A once schedule (an agent's follow-up) is off after its
firing, as always: its work doesn't run again, and its `waited` says so. A body
that sets `waited` is ignored, and an update keeps it.

## A run that does nothing

A firing's run can fail before its first turn: the model refuses its first
call (for want of credits, say), or the run stops before its loop. It did
nothing, so the firing used up nothing:
- **its outcome is `failed_unworked`,** with its `run`;
- **a check's cursor stays where it was,** so the next firing hands the same
  items to a new run, with anything new since;
- **the schedule's `failing` says so,** kept by the service and shown on every
  read: `{since, firings, run, outcome, last}`, the first such firing's due
  time, how many in a row, and the last one's run, outcome and due time. A run
  that works ends it. A body that sets `failing` is ignored, and an update
  keeps it.

A check that couldn't read the app is the same kind of failure, one step
earlier: its outcome is `failed_check`, with no `run`, its cursor stays, and it
counts in `failing` as a run that did nothing does (`run` empty). A read that
fails because the agent was halted or was switching versions is that skip
instead (`skipped_halted`, `skipped_switching`), and counts nothing.

A run counts as doing nothing only when the runner itself stored its error
(it ended the run, or stopped it before its loop) with no turn done, and the
sweep never carried it on. A run whose invocation died is ended by the sweep,
and its turns may be behind what it did, so it never counts.

A repeated delivery of a firing whose run did nothing does nothing either,
says the same, and counts once in `failing`, and so does a late delivery of an
older firing that comes after a newer one was counted.

## A schedule that keeps failing slows down, then pauses

Nothing keeps spending on work that can't succeed:
- **from 3 failures in a row** (`failing.firings`: runs that did nothing, checks
  that couldn't read, check runs that didn't finish, runs that outgrew their
  context), a firing runs only once at
  least twice its step, and at least an hour, has passed since the last failure.
  The others are `skipped_slowed`: no run, nothing handed, and not counted. A
  schedule every 15 minutes runs hourly; a daily one, every other day;
- **at 6, it switches itself off:** `enabled` is false and `failing.paused` is
  true, so tafs can say it was the failures, not the owner;
- **one run that works** ends `failing`, at the full rate again, and so does
  **switching it on again**, by an update or by `POST /schedules/{id}/enable`
  (the service clears it on any off-to-on switch), so a resumed schedule starts
  clean.

Quiet firings, credit waits, halts and switches are never failures, so they
never slow it. A once schedule (an agent's follow-up) fires once anyway and is
never slowed or paused by it. Each step logs one line at the source:
`{"msg": "schedule_slowed" | "schedule_paused", "agent", "schedule", "failing"}`.

## A daily ceiling on an agent's scheduled runs

An agent's scheduled runs in a day (in the schedule's time zone) stop at its
ceiling: the firings its schedules that are on have due that day, plus 8 for the
follow-ups it sets itself, never above 96 (a run every 15 minutes). The runs
counted are its schedules' `run` firings that day, from their history. Past it,
a firing is `skipped_ceiling` and starts nothing until the next day, so a check
that hands everything, or follow-ups that keep coming, can't wake it without
end. The first stop of a day is said once: the schedule's `ceiling: {day, runs}`
(kept by the service; a body's is ignored) and one log line, `{"msg":
"run_ceiling", "agent", "schedule", "runs", "ceiling"}`. A schedule fired by hand
(its trigger route) isn't stopped.

## A check's run that doesn't finish

A check's cursor moves only past items a run finished. A run finished what it
was handed when it ended with an answer. A run paused for its owner holds its
items and carries on from there. A run its owner stopped isn't started again,
and neither is one a halt stopped partway: a halt that lands during a run
drops that run's items (the cursor stays only for a firing that hadn't started
its run).

A run **didn't finish** when it did some work and then failed, or was cut
short: by its turn cap, by its cost cap, or by its reply running out of room
(a reply cut off before its next call looks just like that). What happens to
its items depends on one thing: whether anything it did can have changed
something outside it.

- **It changed nothing: the items go again.**
  - The firing's outcome is `failed_retrying`, with its `run`. The cursor
    stays, and `failing` stays as it was.
  - The next firing hands the same items to a new run, with anything new
    since. That run's input says an earlier run didn't finish them, and to
    check in the app what was already done for each before acting.
  - **Three runs at most** (each list's `tries` counts its own). After the third, the
    cursor moves past the items, the outcome is `failed_unfinished`, and it
    counts toward `failing`. `tries` stays at 3 until the check hands a run
    items again, so a batch no run can finish never costs a run at every
    firing for good.
- **It may have changed something: nothing is handed again, so nothing is
  done twice.** This is the rule for anything that moved money.
  - The outcome is `failed_unfinished`, with its `run`. The cursor moves past
    the items, as it always did.
  - It counts toward `failing`, so whoever shows the schedule tells the owner.
    The run's own record says what it did (`done`).
- **A turn of it was declined** (a safety classifier): the same as above. A
  new run with the same items would only be declined again, so they aren't
  handed again, the cursor moves, and it counts toward `failing`.

**"May have changed something" is decided from KIFF's word on each call that
acts, never from the call's error mark.** KIFF marks its own answers as
errors, among them a call it sent whose answer was lost, and that call may
have paid or refunded. A run keeps the count in its record (`run.Run.Sent`;
not in the API's view of a run):

| A call that acts | Counts as sent |
|---|---|
| went through | yes |
| sent, the answer lost (`unknown`), or not in yet (`forwarding`, `sending`) | yes |
| still being decided (`deciding`): not sent yet, and another attempt of the same call may still send it | yes |
| sent, and the vendor failed it | yes |
| any state this runtime doesn't know, or none (a tool outside KIFF) | yes |
| held for the owner, refused, or failed before sending | no |
| a trial's, or one refused back to the model unmade | no |

A read never counts. What a read is comes from the tool's mark, as its
connection gives it. A run the sweep carried on or ended counts as having
changed something, whatever it kept: its turns may be behind what it did.

A plain schedule hands its run nothing to give back. Its run that started and
worked is `run`, however it ended, as before, with one exception below.

**A run that outgrew its context counts as failing.** A run that did some work
and then failed because what it had to read grew past the model's context
window ends ERROR with the same words as any failed run, and `stop:
context_overflow`. The same work handed again would only outgrow it again, so
its firing is `failed_context_overflow`, with its `run`, and counts toward
`failing`, for a plain schedule too. A check's items follow the rule above: a
run that changed nothing hands them again (the cursor stays and `tries` counts
it, three runs at most), one that may have changed something never does (the
cursor moves). Either way it counts, so a schedule whose work no longer fits
slows down, then pauses, and the owner hears. One that outgrew it on its first
turn did nothing, and is `failed_unworked`.

A repeated delivery of a firing whose run didn't finish says what the first
delivery said, and counts once, in `tries` and in `failing`.

**A `once` schedule is off after its firing, whatever came of it,** this one
included. An agent's own follow-ups are `once` schedules. A follow-up whose run
did nothing doesn't run again, and its `failing` stays to say so (`firings`
1). What the owner changed while the run went is kept. One they moved to
another time meanwhile stays on, for that time. Trying a once schedule's work
again, later, isn't done today.

The service can't reach the owner: whoever shows the schedule tells them,
once for each run of failures, and at once for a `once` schedule, whose work
won't run (kiff/tafs alerts on `failing`).

## What a run is told of the last one

Each firing's run gets one more line after its input, from the runtime and not
from the agent's notes: when its schedule's last run that did any work ended,
and how (it finished, failed, was stopped by its owner, or was cut short by
its turn or cost limit or by running out of room), with the start of its last
answer (up to 400 bytes), marked as the run's own words, not the runtime's. A run that did work is the newest one of the
schedule's last 10, other than this one, that did at least one turn and has
ended; a run paused or still going isn't one. With none, the line says the
schedule has no earlier run that did any work. An agent that keeps notes on
its progress can check them against it.

The scheduler may deliver a firing more than once. Every delivery of one
firing carries the same key, so it starts one run however often it comes.

## Routes

| Route | What |
|---|---|
| `POST /schedules` | store a schedule and set it to fire; its agent must exist |
| `GET /schedules`, `GET /schedules/{id}` | the tenant's schedules, one schedule |
| `PUT /schedules/{id}` | change it; safe to repeat if setting it to fire failed |
| `DELETE /schedules/{id}` | remove it |
| `POST /schedules/{id}/enable`, `/disable` | turn it on or off |
| `GET /schedules/{id}/runs` | the runs it started |
| `GET /schedules/{id}/firings` | its firings and what came of each |
| `POST /schedules/{id}/trigger` | fire it by hand, where runs can be executed; `{key?, notify?}`, one run per key |

## How tafs uses them

A taf's dial in [tafs](https://github.com/kiff/tafs) writes its When ring as
schedules here: daily, weekdays, weekly, several times a day and every N
minutes become `cron`; once becomes `once`; the month's last day becomes
`monthly_last_day`, all in the time zone tafs cloud gives the schedule. Its If busy stop is `busy`
(`skip` or `latest`), an app check is `check`, and a follow-up the taf set
itself shows on the dial until it fires. A dial change becomes schedules only
when the owner makes that version live. Pausing a taf turns off every one of
its schedules, its follow-ups included.
