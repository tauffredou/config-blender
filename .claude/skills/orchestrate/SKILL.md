---
name: orchestrate
description: Pipeline mode. The user specs tasks one after another in this session; as soon as a spec is agreed, a child session implements it asynchronously in its own worktree and ends in its own PR, while the next spec is discussed here. Use when the user wants to spec in sequence and implement in parallel, or hands over a list of tasks/issues to run as child sessions.
---

# Orchestrate (spec in sequence, implement in parallel)

This session is the **orchestrator**. It is where the user and Claude **spec**
each task together. Implementation never happens here: every agreed spec is
handed to a child session that works asynchronously while the next spec is
discussed.

```
spec A (here) → launch child A ─────────── async ──→ PR A
                  spec B (here) → launch child B ─── async ──→ PR B
                                    spec C (here) → launch child C ──→ PR C
```

Input per task: free text, or an issue number (`gh issue view <n>`).

## Loop, for each task

### 1. Spec (here, with the user)

- Refine the spec with short directives and questions until it is
  unambiguous: behaviour, which surface it touches (resolution engine / CLI /
  central API / controller + CRD / webui), edge cases, what is out of scope.
  When the design docs settle a point (`CONCEPTION.md`, `docs/0N-*.md`), cite
  the section instead of asking. This is the only interactive step. Ask one
  precise question at a time and propose a default.
- The session tools are deferred: load them first with one ToolSearch
  `select:mcp__ccd_session_mgmt__list_sessions` (alone in its message; the
  same for `select:mcp__ccd_session__start_session` before the first launch).
- Before closing the spec, check **overlap with work in flight**:
  `mcp__ccd_session_mgmt__list_sessions` `{"linked": true}`, `gh pr list`,
  `git fetch origin main`. Compare the areas (packages, views, contracts) of
  the new spec with each running child's brief.
  - No overlap: go on.
  - Overlap, or the new task needs code from an unmerged child: tell the user
    in one line and offer the two options: **stack** (child cut from that
    child's branch via `source_branch`, PR against it or rebased after merge)
    or **hold** (launch once the other PR is merged). Default: hold.
  - **Shared contracts** count as overlap even when the files differ: the
    `recipe` types (`Recipe`, `Layer`, `MergeRule`), the central HTTP API
    (`internal/centralapi`, consumed by `centralclient`, the CLI and the
    webui), and the `ConfigBlend` CRD (`api/v1alpha1` and its mirror
    `deploy/crd/configblend.yaml`). Two tasks changing the same contract:
    hold the second.
  - **One kind cluster.** `configblender-mvp` is shared by the whole machine:
    at most one running child may use it (`task kind:load`, `crd:install`,
    the kind round-trip test). A second one is held.
- Ask whether the task needs a **human check** (the user trying it in the
  running webui or CLI). Propose a default: yes when the change is visible in
  the webui or changes CLI output, no for engine-internal, controller, CI and
  tooling changes. The answer goes in the recap and in the child's brief.
- Close with a 3-5 line recap (human check: yes/no included) and the user's
  "go" (an explicit "go", "ok", "lance" or equivalent). The spec being agreed
  IS the go: do not ask a second confirmation. Only a "go" given **after the
  last recap** counts: if the user corrects or adds something in reply to a
  recap, update the recap and ask for the "go" again.

### 2. Launch (immediately after the go)

One `mcp__ccd_session__start_session`: `use_worktree: true`,
`context: "fresh"` (a fork only when the spec leans on a long exchange that the
brief cannot carry), `initiation: "user_asked"`, `wake_when_done: true` (so
this session is continued when the child ends its turn), and
`source_branch: "main"` with `branch_name` set. The worktree is cut from the
local `main`, which can lag `origin/main`: the brief below makes the child
fetch and rebase. Before the call, write a bold title line and one sentence
(harness requirement). Max 4 children at once; if the limit is reached, say so
and queue the task.

Brief template, in your own words, never "as discussed":

```
Goal: <one sentence, user-visible outcome>
Spec: <the agreed behaviour: rules, edge cases, wording of user-facing text,
  decisions taken and why, the design-doc sections that apply, what is out of
  scope>
Area: <packages / files / views involved>
Branch: feat/<slug> or fix/<slug>. First `git fetch origin main`, then base
  the branch on `origin/main` (not on the local `main`). Never commit on main
  (a committed hook refuses it, see `docs/checks.md`).
Human check: yes | no
Rules: follow CLAUDE.md. Go through `task` (a fresh worktree has no built
  webui: run `task webui:build` once, or raw `go build/test/vet` fail on the
  `//go:embed ui`). Use the project agents for the heavy lifting when the
  work sits in one scope: `go-backend`, `k8s-controller`, `webui`.
  Do NOT use `task dev:server` as-is: it is pinned to `:8091` and
  `/tmp/configblender-dev`, shared by every session. Run your own instance
  from this worktree: `CONFIGBLENDER_ADMIN_USER=admin
  CONFIGBLENDER_ADMIN_PASSWORD=devpassword go run ./cmd/server
  --recipe-db <your scratch dir>/recipes.db --addr :<free port>` (check the
  port owner with `lsof -i :<port>` first).
  Kind cluster: <allowed | not allowed for this task>.
  Human check yes: leave your server running after verifying and end the
  report with the URL, the admin login and the 3 or 4 things to try. Human
  check no: verify with tests, then stop your server and delete your scratch
  Recipe DB.
Done when: `task check` is green, the change is verified in the browser when
  visible in the webui, the PR against main is open with a clear description,
  and its CI run is green (`gh pr checks <n>`; fix it if it fails). Do not
  merge.
If blocked on a product or design decision: message the orchestrator with ONE
  precise question and the options you see, then wait. Do not guess.
Friction note: end your final report with three short lines. Slowed me down:
  <...>. Had to guess: <...>. A check that would have caught it: <...>.
  Write "nothing" when there is nothing.
```

Then, in one line, say the child is running and **go straight back to the next
spec**: do not wait for it.

## Reports and questions arrive while specing

Children report asynchronously, so a message can land in the middle of
another spec. Handle it briefly and return to the spec in progress.

- **A child asks a question:** if an earlier decision or a design-doc section
  already settles it, answer it with `SendMessage` to its `local_…` id.
  Otherwise relay the question to the user as-is, **marked with the child's
  task title**, and forward the answer (quote the user's words). The user may
  also open the child and answer there: that is expected, do not interfere.
- **A child finishes:** go to "Verify" below, then give the user a one-line
  result ("A: PR #n, check green, 2 things to look at") before resuming. With
  a human check, add the URL and what to try, and say the PR waits for the
  user's "valide".
- **A child fails or stalls:** say so in one line with the cause, propose
  relaunching or taking it over in its own session.

## Verify (a child's report is not proof)

CI (`.github/workflows/ci.yml`) runs on every PR against `main`: the same
tasks as `task check`, plus `-race` on the tests (see `docs/checks.md`). A
green CI run on the PR's head commit is part of the bar, and it is the proof:
the child's own "check is green" is not.

For each finished child, check yourself:

- `gh pr view <n> --json state,mergeable,statusCheckRollup,files`: files match
  the area in the brief, nothing unrelated; the `CI` check is green on the
  head commit (pending: wait for it; red: send it back to the child).
- No need to re-run `task check` by hand when CI ran on the PR. Only when it
  did not run (no check in the rollup, e.g. a workflow problem): run
  `task check` yourself in the child's worktree
  (`git -C <worktree> status --short` must be empty first) and report the
  real result.
- Skim the diff for scope creep, for a contract change the brief did not
  announce (`recipe` types, `internal/centralapi`, the CRD and its YAML
  mirror kept in sync), and for clashes with other open PRs.
- Bind the PR with the ccd_pr tools (`get_status`, then `bind_pr` if it is
  not reported). Auto-fix belongs to the child: do not enable a second
  watcher here on a child's PR.

## Validate, then merge on the user's word

A PR is **validated** when its CI run is green on the head commit, it is
mergeable, the diff skim is clean and, for a human check "yes", the user has
said "valide".

Merge only when the user says so for that PR ("merge #7", "merge les PR
validées"): their word is the authorization, nothing else is. One PR at a
time, in the order that keeps the shared contracts simple (say it before
merging). For each:

1. `gh pr view <n> --json mergeable,statusCheckRollup`: still mergeable (and
   green), else stop and say why.
2. `gh pr merge <n> --squash --delete-branch` (squash is the repo's history
   style). If the local branch delete fails because `main` is checked out in
   another worktree, the merge still landed: delete the remote branch by hand.
3. `git fetch origin main`, then check the remaining open child PRs: a
   conflict goes to the child that owns it via `SendMessage`, and the next
   merge waits for its fix and a green CI run.

Nothing deploys on merge. Never push a child's branch, never turn on the
repository's auto-merge.

## Close a child session

A child is closed once its PR is merged, or abandoned by the user's word
(`gh pr close <n>` also needs that word). Never close one whose PR is still
open and wanted.

1. Ask the user once, naming each session: archiving needs an explicit yes
   for each named session.
   Before archiving, copy the child's **friction note** (see the brief) into
   `.claude/retro-notes.md`: one dated entry with the task title, PR number
   and the three answers. That file is local and untracked (keep it out of
   commits). A full retro right now is for a real incident only (a PR redone
   twice, the user steering the child by hand): then do the "Retro" below on
   that child before archiving it, since archiving stops its process.
2. Clean up before archiving. A child that had a human check "yes" still has
   a server and a scratch Recipe DB up: `SendMessage` it to stop its server,
   delete its scratch DB and confirm. Then check yourself: its port is free
   (`lsof -i :<port>`) and `git -C <its worktree> status --short` is empty (an
   uncommitted worktree is kept on disk by the archive; say so, and discard it
   with `mcp__ccd_host__discard_kept_worktree` only if the user asks). A child
   that used the kind cluster leaves it in the state the brief asked for. A
   child with human check "no" already cleaned up: skip the message.
3. `mcp__ccd_session_mgmt__archive_session` with `session_id` and a `reason`
   such as "PR #7 merged". It stops the session's process and cleans its
   worktree, and the session can be reopened from the Archived list. If it
   refuses (still working, pinned, open on screen), say which and let the user
   close it.
4. `mcp__ccd_session_mgmt__stop_session` is for a child stuck mid-turn, not
   for closing. `delete_session` is permanent: only when the user asks to
   delete.
5. Once, offer the setting `auto_archive_on_pr_close` (`ccd_settings`) so
   merged sessions archive themselves; turn it on only on the user's yes.

## Retro

A retrospective improves the repo's environment (checks, pointers, steering
files, tools), never the feature itself. It runs on several sessions at once
because a friction that comes back is the one worth fixing; run it when
`.claude/retro-notes.md` holds 4 or 5 entries, once a week, or when the user
asks, and always on an incident child before archiving it.

1. Read `.claude/retro-notes.md`, group the entries by category (automated
   checks, navigation, steering files, tool economy, information access) and
   count the sessions behind each finding.
2. For a finding that needs the transcript (an incident), `SendMessage` the
   child still open to review its own session and report, or read the record
   with `mcp__ccd_session_mgmt__search_session_transcripts` when it is
   already archived.
3. Present one list to the user, most severe first. **Threshold:** a finding
   seen in 2 or more sessions is a solid candidate; a one-off is listed
   below the line unless it is mechanical, meaning a deterministic check
   (a test, a CI step, a hook) would have caught it: build the check at the
   first sighting, and prefer it over a written rule.
4. Each finding the user accepts becomes the next spec in the loop. When the
   list is dealt with, empty `.claude/retro-notes.md`.

## End of the series

When the user says the series is over (or no spec is left and every child has
reported), give one table: task, PR link, check state, validation (human check
done / not needed), merge order. Once the PRs are merged, offer to close the
children as described in "Close a child session".

## Don't

- Don't implement a spec here, not even a small one (a one-line fix the user
  asks for outside the series is fine).
- Don't start a child before the spec is agreed, or hold the user up waiting
  for one.
- Don't run two writers on the same files or the same contract.
- Don't invent a child's result or call a task done before "Verify".
