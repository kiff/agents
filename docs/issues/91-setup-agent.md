# The setup agent: what #91 delivers

**Issue:** [#91](https://github.com/kiff/agents/issues/91) · **Status:** in progress (the `show` components, merged in #92; the `planque` tool, merged in #93; the draft tool and its claim, merged in #94; the nightly simulated-owner test, merged in #96; a run against Stripe in test mode is left).

## What it's for

In the tafs setup chat (kiff/tafs#50), the owner says what to connect, and a
setup agent does it: plans, asks planque for a grant, waits for the owner's
Face ID and vendor sign-in, checks it works, and hands over a working taf.
The app draws what the agent shows; the agent never takes the app's word for
what was approved.

## Delivered

**The `show` tool (contract 1, written on #91).** One component per call:

| `type` | Fields |
|---|---|
| `steps` | `title`; `steps`: `[{label, status}]`, status `pending`, `active`, `done`, `failed` or `skipped` |
| `notice` | `tone` (`info`, `success`, `warning`, `error`), `title`, `text` |
| `confirm` | `text`; `options`: `[{value, label}]`, 2 to 4 |
| `approval` | `grant` (planque), `draft` (KIFF, optional) |
| `sign_in` | `grant`, `service` |
| `result` | `taf`: `{agent, name, job, draft}` (`job` is one of tafs' jobs, such as `refunds`; `draft` is the KIFF draft the owner confirmed: what tafs cloud starts the taf from); `text`; `tools` |

- **Checks:** every component has a `type` and an `id` (1 to 64 of `a-z 0-9 - _`). The tool refuses anything else, as a result the model can correct: a field another type uses, an unknown field, a text over 2,000 characters, more than 20 steps, or outside 2 to 4 options.
- **Updates:** showing an `id` again replaces that component in the app.
- **Access:** it is an `Own` tool, so `tool.Check` is unchanged.
- **Opt-in:** a definition turns it on with `"show": true`; it is off unless set (`TestShowIsOptIn`).

**A new event kind, `component`.**
- **Recording:** when the `show` tool's result carries a component (`tool.Result.Component`, kept out of the tool result's own event), the loop records it as a `component` event. Only a tool that implements `tool.Shower` can put a component in the chat; `show` is the only one.
- **Two shapes, by where the app reads it:**
  - **the live stream** carries an `agent.Event`: `{"kind":"component","call_id":"…","component":{…}}`;
  - **`GET /sessions/{id}`** carries a `session.Event`: `{"kind":"component","seq":12,"time":"…","body":{…}}`.
- **Keeping:** a component is kept like the agent's messages. A keep policy may leave components out (`session.Defaulted`); they then take `agent_message`'s rule, so every definition stored before this keeps working. A rule of their own is checked like any other.
- **History:** the model sees what it showed. `chat.Conversation` brings each component back as `[shown] {…}`, so an answer such as `[approval connect-stripe] approved` can be followed up with the grant it named.

**Tests:**
- `tool/show`: `TestEveryComponentIsShown`, `TestWhatDoesNotFitIsRefused`;
- `agent`: `TestAShownComponentIsKept` (kept after the run, while the call that showed it isn't; streamed; a refused component records nothing), `TestOnlyShowPutsAComponentInTheChat`;
- `session`: `TestAComponentDefaultsToTheMessagesRule`;
- `chat`: `TestHistoryKeepsWhatWasShown`.

Turning off each guard fails its test.

**The `planque` tool (contract 2, on kiff/planque#1).** The agent asks planque for access to a vendor account for a taf, and follows the request.

- **`request {server, agent, tools}`:** `POST /v1/accounts/{tenant}/grants` with the agent's own KIFF key, which planque checks with KIFF. Each tool may be narrowed with `fixed_arguments` and `arguments`, as planque takes them.
- **`status {grant}`:** `GET …/grants/{id}`. It is `pending`, `approved`, `signed_in`, `connected`, `failed` (with a reason) or `disconnected`.
- **What the model reads:** the grant's `id`, `status`, `text` (what the owner will read), `tools` and `reason`; not its digest, request or audience.
- **Refusals:** planque's errors come back as readable results, for example `409` before the owner's phone is enrolled. A malformed ask, or a grant id with `/`, `?` or `#`, never leaves the tool.
- **Catalog discovery:** `catalog {grant}` follows vendor pages, keeping names before descriptions or arguments. A reply stays under 100 KiB; `shortened` marks omitted details, while `truncated` means the list is incomplete. `catalog {grant, tool}` searches for that tool's full description and arguments. Each call follows at most 20 pages, accepts at most 16 MiB per page and retains at most 16 MiB before bounding the reply. When more tools remain, `next_cursor` resumes with `catalog {grant, cursor: next_cursor}` (or with `tool` to continue a search), including when the limit falls inside a vendor page. Vendor errors, skipped entries and repeated cursors never become a false claim that every tool was listed or a tool is absent.
- **A long catalog is searched, not given up on (kiff/tafs#476, gap 1):** `catalog {grant, q}` reads the grant's pages and answers the tools whose name or description has every word of `q`, in full, up to 20 at a time with a cursor; no match says so without claiming the tool is absent when pages or entries were skipped.
- **A guessed name is answered with the real ones:** `catalog {grant, tool}` for a name the grant's catalog doesn't have, once every page was read with nothing skipped, is refused with every tool it does have, by its own name (and its provider's slug), one line each from its description's first line (at most 160 bytes, cut on a character), bounded by the catalog's 100 KiB with the rest counted. So a name the grant doesn't serve turns into a choice among the ones it does, or a plain word to the owner that none fits (`noToolNamed`; the Qonto re-test, 27 Nov: two such refusals of `list_bank_accounts`, Qonto's own balance read, which the grant didn't serve, named no tool).
- **A request names the chat that asks:** every `request` that makes a grant (by server, key, catalog entry, browser entry, or a reused sign-in) sends `session`, the chat's id as the runner gives it (`run.RefFrom`), never anything from the model's input, and nothing with no run or an id planque wouldn't take (`withSession`). planque keeps it beside the grant, never in the request the owner signs, so a chat's delete in tafs cloud can end what that chat asked for that no taf uses, however the app followed the chat.
- **Finding tools and events before connecting (kiff/planque#87):** `search {q, apps?, cursor?}` is `GET …/catalog/tools?q=…`, planque's search over tools across every app the catalog can connect, each tool with its app and the app's state (`available`, or `needs_setup` until an operator sets it up); `events {entry}` is `GET …/catalog/{entry}/events`, an app's events before any connection, and `events {grant}` is `GET …/grants/{id}/events` once connected. Both only read, and are passed through as planque answers them. A malformed `q`, an app slug or an entry with a path never leaves the tool.
- **App guides:** a search carries the guides of its first three apps and `request {entry}` that app's (`GET …/catalog/{entry}/guide`, as data, beside `guides_note`); `guide {entry}` reads one app's guide alone, a read, and an app with no guide (or none planque could serve) answers `guide: null` with a plain note, never planque's error.
- **Access:** asking grants nothing, so it is an `Own` tool; the agent never sees a vendor token.

**Opt-in per definition: `planque`.** A definition names planque's URL (https, no path). The server allows it exactly, as it does gateways (`AGENTS_PLANQUES` on Lambda; none by default), and checks it before the agent's key is looked up, so a key is never sent to a planque the server doesn't allow.

**Tests:**
- `tool/planque`: `TestRequestAndStatus`, `TestRefusalsAreReadable`, `TestALargeCatalogIsBounded`, `TestEveryToolKeepsItsName`, `TestSearchAndEventsBeforeConnecting`, `TestCatalogSearchesByWords`; `TestCatalogFollowsVendorPages`, `TestCatalogResumesInsideVendorPage`, `TestCatalogResumesAfterPageLimit`, `TestCatalogAcceptsWireLargerThanModelReply`, `TestCatalogRejectsBrokenPagination` and `TestCatalogHandlesWireFailures` guard discovery and its limits;
- `registry`: `TestBuildGivesThePlanqueToolOnlyForAnAllowedPlanque`, and `TestCheckRefuses` for an http planque and a planque with a path.

Turning off each guard fails its test: the allowlist, the URL check, the agent's own key, the trimmed view, the grant id's path, and readable refusals.

**The draft tool and its claim (agreed on kiff/tafs#50, option b).** The setup agent submits a taf's KIFF draft (its agent and Cards). KIFF answers with the draft's claim secret, shown once, which mints the taf's key. The key never passes through the model, the phone or tafs cloud.

1. **Submit (`kiff_draft`, `submit {agent_id, label, notice}`):**
   - `notice` is the id of the newest rules notice in the chat. Its rules are read from the chat's own record and go to KIFF as they were shown, with the account's tool each is for beside them, from planque's list. KIFF writes the taf's Cards. Whose idea a rule or a figure was stays out: only the owner's own session says it, in tafs cloud;
   - the model hears every rule KIFF can't hold at once. Where KIFF asks before every call of a tool the notice says runs, it hears KIFF's own reason for each (`asks_anyway`: `why`, and in `needs` the figures that would let it run) before it shows any approval. A figure is the owner's, from what they said or asked for once; a reason with no figure is said on the notice as a fact, and nobody is asked to agree to it. A figure that KIFF put on no Card, since its tool asks every time anyway (`on_no_card`), goes from the notice, which says why; where the rule is mended so that the tool runs, it stays, and counts;
   - beside a purchase that goes by itself, a rule that has the same browser ask, or stop at a figure, is taken only where the owner chose it (their typed words, or a pick on a question that named the tool and offered both ways) or where KIFF said in this chat that it asks;
   - Cards sent by a conversation that began before this are still taken;
   - the tool posts `POST /v1/me/agent-drafts` with the setup agent's own key;
   - it keeps the claim secret sealed under the tenant (`drafts.Store`): in the table, sealed with one KMS key under the encryption context `{purpose, tenant, draft}` taken from the call, when `AGENTS_DRAFTS_KMS_KEY` is set (`store/dynamodb` `Drafts`). A record is kept 48 hours unclaimed (past KIFF's one-day claim window) and 14 days once claimed, and with no end while it holds a live key (a claim halfway, or a mismatch, until the owner revokes it). One past its time reads as gone before DynamoDB removes it. Records written earlier as secrets under `AGENTS_DRAFTS_PREFIX` are only read (`drafts.Moving`), never written, until they've outlived their use. Without the key, records stay secrets, as before;
   - the model reads only the draft's `id`, `agent_id`, `status` and `card_ids`, and KIFF's refusals.
2. **Confirm:** the phone confirms the draft behind the approval's Face ID (contract 4, in the app).
3. **Claim (`POST /drafts/{draft_id}/claim {"key_ref"}`):** tafs cloud asks, with its verified tenant call. kiff/agents, in this order:
   - refuses a draft another tenant submitted (404);
   - answers the same on a retry with the same `key_ref`, and refuses another one (409);
   - refuses a `key_ref` that holds another agent's key **before** asking KIFF to mint (409);
   - claims the key with the sealed secret (`POST /v1/agent-drafts/{id}/claim`). KIFF's 409 (not confirmed yet, or already claimed or discarded) and 410 (expired) are answered 409 with what to do;
   - **holds the minted key in the draft's record at once,** in place of the claim secret, so a claim that fails after this point is finished by its retry: KIFF mints a key only once;
   - checks with `/v1/me` that the key is bound to the draft's agent on this tenant. If KIFF can't be asked (a timeout, a 5xx), the claim returns that error, keeps the key held, and the retry asks again. Only KIFF naming another tenant or agent is a mismatch: then the key is kept in the record, flagged and logged with the draft and key ids for the owner to revoke in KIFF, and it is never stored where a definition can name it;
   - creates the key's secret where the registry reads it, never replacing one;
   - drops the key from the record, and answers `{"agent_id"}`.

   With `"connect": true` in the body, the apps that the draft's one approval names are connected too. Once the key is stored, kiff/agents asks planque (`POST /v1/accounts/{tenant}/drafts/{draft}/connect`) with that very key, and answers `{"agent_id", "connect", "connections"?}`:
   - `connect` is `answered`, with each app in `connections` as `{grant, app, status}` (`connected`; `changed`, which only a new approval opens; `failed`, ask again); `none`, no approval there names an app; `refused`, the approval doesn't check or is too old to connect by; or `unread`, nobody could say: ask again;
   - planque reads the approval from KIFF and checks who signed it, so the key only says which account and agent asks;
   - the claim stands whatever comes of it, and the same request asks again. One approval connects an app once: an app its person has removed since isn't connected again;
   - only a claim does this. No tool is offered for it, so a taf's model can't ask for its own apps.

   A claim that stopped anywhere after the mint (before storing the key, or after storing it but before recording itself) is finished by its retry, without a second claim.
4. **Store:** tafs cloud stores the taf's definition with that `key_ref`.
5. **List (`GET /drafts?claimed=false`):** tafs cloud asks, with its verified tenant call, for the tenant's drafts no taf has claimed, so Home can show a taf whose Card was approved before its definition was stored (kiff/tafs#1652). Each comes as `{draft_id, agent_id, name, requester}`, never a secret or key: `name` is the draft's label and `requester` who the setup's run was for, both kept at submit from the run (the runner's mark, never the model's input). Claimed drafts, mismatches, records with no agent and records past their time aren't listed. A record written before the label and requester were kept is listed without them: tafs cloud then names it as Coach did and shows no Discard, since it can't tell whose it is. The label is kept trimmed and at most 100 characters. Only `claimed=false` is served (400 otherwise). A store that can't list (the secrets one) answers 404, which tafs cloud reads as none.

**Opt-in:** `"drafts": true` on a definition. The server offers drafts only with `AGENTS_DRAFTS_PREFIX` set. That prefix must not overlap the agents' key prefix, so no key reference can name a claim secret. The function's role needs `secretsmanager:CreateSecret` on the agents' key prefix, `GetSecretValue` and `DeleteSecret` on the drafts' prefix, and `kms:Encrypt` and `Decrypt` on the drafts' key, only with a draft's encryption context (`infra/aws.sh`).

**Tests:**
- `drafts`: `TestUnclaimedListsTheDraftsNoTafHasClaimed`, `TestSubmitKeepsTheSecretFromTheModel`, `TestClaim`, `TestClaimNeverReplacesAnotherKey`, `TestARetryFinishesAnInterruptedClaim`, `TestARetryFinishesAfterTheKeyWasMinted`, `TestAKeyForAnotherAgentIsNotStored`, `TestAMismatchedKeyIsKeptForRevoking`, `TestKIFFFailingAfterTheClaimIsNotAMismatch`, `TestKIFFFailingOnAHeldRefIsNotTaken`;
- `drafts/kiffapi`: `TestClaim`;
- `tool/drafts`: `TestSubmit`;
- `drafts`, the apps: `TestTheClaimedKeyConnectsItsOwnDraft`, `TestAPlanqueThatCouldntBeReadIsUnread`;
- `tool/planque`, the apps: `TestADraftsAppsAreAskedForWithTheTafsOwnKey`, `TestAPlanqueThatDoesntAnswerIsUnread`, `TestOnlyAClaimConnectsADraftsApps`;
- `server`: `TestClaimRoute`, `TestAClaimConnectsItsAppsWhereAsked`, `TestNoClaimRouteWithoutDrafts`;
- `registry/secretsmanager`: `TestDraftRecords`, `TestKeysAreCreatedNeverReplaced`, `TestARefBeingDeletedIsTaken` (a removed taf's key, scheduled for deletion, is taken: 409, not 500);
- `registry`: `TestDraftsIsOptIn`.

Turning off each guard fails its test.

**The setup agent itself (kiff/tafs#53).**
- **Its definition:** `setupdef.ts` in kiff/tafs: `show`, `planque` and `drafts` on, KIFF's gateway, and a cost cap per run.
- **Its key:** it holds no tools. Its key comes from a no-tools draft and carries no role, so it can call none of the account's tools. KIFF's gateway lists it only KIFF's own (`kiff_card`, `kiff_pending`). That replaces "its own Card allows setup only": no Card is needed for an agent that can call nothing.
- **What the model is told of a rule:** `show` says it, on a rules notice: what each call does, each limit with what happens past it, and the owner's own words the tool is for. It writes no Card.

**The simulated-owner end-to-end test (`cmd/e2e`, #96).** A scripted owner talks to the setup agent and ends with a Refunds taf. The runtime runs in the test's process, at the commit tested. The model, KIFF (a test account), planque and the vendor are the real services.
- **The flow:**
  - the owner's phone (a stable P-256 key) approves planque's grant;
  - it signs in at kiff/planque's fake vendor (an MCP server behind its own OAuth, which consents on its own and registers only planque's callback);
  - it confirms the sign-in, then the taf's draft;
  - the taf's key is claimed into the agents' keys.
- **It fails if:**
  - the agent shows a result without a confirmed draft (a skipped approval);
  - any key, session, token or claim secret appears in what either agent's runs recorded, by value or by KIFF's prefixes;
  - the vendor receives anything but the one refund inside the Card (300 cents). The 90000-cent one is refused by the Card.
- **Ended, December 2026:** the nightly run and this scripted owner are gone. They played Coach inside this repository. Coach is tried where people meet it, by a sentence typed to it on our own test account: `cmd/e2e -say`, `.github/workflows/e2e-say.yml`, by hand.
- **The one-time setup:** `-signin`. A person approves KIFF's device sign-in for the test phone (90 days), and the setup agent is made from a no-tools draft. Where the account's Setup already holds Cards (Setup's read Cards, which KIFF issues as the owner approves Setup's reads, and which it counts even once revoked), KIFF refuses that draft: `-signin` then renews the session alone, keeps Setup's key, writes an empty second line, and names each of Setup's Cards in its log, a grant's id cut to its last 4.

## Left

- **On demand against Stripe in test mode:** the same scenario at `mcp.stripe.com`, with a person completing Stripe's sign-in.

**Out of #91:** the workspace host. It served the relay that planque replaced; #86 stays open.
