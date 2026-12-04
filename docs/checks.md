# Checks: `task check`, CI and Claude Code hooks

`task check` is the local equivalent of the CI workflow
(`.github/workflows/ci.yml`). CI calls the same Taskfile tasks, so "check is
green" means CI will not fail on something the local run could have caught —
except a data race, which only CI (or `task test:race`) looks for.

## What each task runs

| Task | Runs | Notes |
|---|---|---|
| `task fmt` | `gofmt -l` on the tracked Go files (`git ls-files '*.go'`) | fails and lists the files if anything would change; `task fmt:fix` rewrites them |
| `task build` | `go build` of `manager`, `server` and `configblender` into `bin/` | |
| `task vet` | `go vet ./...` | |
| `task test` | `go test ./...` | no Kubernetes cluster needed |
| `task test:hooks` | `.claude/hooks/test-block-commit-on-main.sh` | test table of the commit-on-main hook, ~1.5 s; see [the hooks section](#claude-code-hooks-claudesettingsjson) |
| **`task check`** | `fmt`, `build`, `vet`, `test`, `test:hooks`, in that order | CI minus `-race`; run before committing |
| `task test:race` | `go test -race ./...` | **on demand only**: CI runs it, `check` does not, to keep the local loop fast. Run it when you touch concurrency |

`build`, `vet`, `test` and `test:race` all depend on `task webui:build`
(`npm ci` + `npm run build`, i.e. `vue-tsc -b && vite build`): `//go:embed ui`
in `internal/centralserver` does not compile without the built webui. That
build is also the only check the webui has (type-check + bundle; no tests, no
linter).

### Local timings

Warm build cache, Apple Silicon laptop, 2 runs each, `time` wall-clock; per-package times are those `go test` prints
in the same run):

| | Before | After |
|---|---|---|
| `go test -race -count=1 ./...` | 42.1–43.1 s | 8.7–9.3 s |
| `internal/centralserver`, `-race` | 39.4–40.2 s | 5.8–6.6 s |
| `go test -count=1 ./...` | 9.1–9.7 s | 7.2–7.5 s |
| `internal/centralserver`, no `-race` | 6.6–7.2 s | 3.7–4.8 s |

The cost was bcrypt: every test account was hashed at `bcrypt.DefaultCost`
on creation and compared at that cost on every login, and the race detector
instruments each Blowfish round (a CPU profile of `internal/centralserver`
under `-race` put ~2/3 of the samples in bcrypt and the race runtime it
called). Tests now open their store with
`recipesource.WithPasswordHashCost(bcrypt.MinCost)` (or
`userdb.WithBcryptCost` for a bare `userdb.Store`); production construction
never passes it, and `cmd/server`'s `TestProductionPasswordHashCost` fails if
the server's own path (`openStore` → `bootstrapAdmin`, `SetUserPassword`)
stores a hash below `bcrypt.DefaultCost`. Existing hashes verify whatever
their cost (bcrypt records it in the hash). No `t.Parallel()` was needed.

## What CI adds

One workflow, on every pull request targeting `main` and every push to `main`,
with two jobs that run in parallel:

- **`lint-build`**: `task fmt`, `task webui:build`, `task vet`, `task build`,
  `task test:hooks`;
- **`test`**: `task webui:build`, `task test:race`.

Both jobs build the webui (~10 s): `//go:embed ui` needs it, and building it
twice side by side costs less wall-clock than one job waiting for the other's
artifact. Compared to `task check`:

- the tests run with `-race`;
- it starts from a clean checkout (no stale `bin/`, `node_modules` or embedded
  UI), with Go at the version in `go.mod` and Node at the version in
  `webui/.nvmrc`.

It builds no Docker image, starts no kind cluster, deploys nothing and uses no
secret (`permissions: contents: read`). The kind round trip stays a local,
manual check. The shared setup (Go, Node, Task, caches) is the local composite
action `.github/actions/setup`. Task is the release binary at the version
pinned in the workflow (`TASK_VERSION`), checked against the release's
SHA-256 (`TASK_SHA256`, change both together).

Read a run with `gh pr checks <n>` or `gh run view <id> --log-failed`.

### Caches

- **Go** (`~/.cache/go-build` + `~/go/pkg/mod`), one entry per job: key
  `go-Linux-<job>-go<version>-<hash of go.sum>`. The two jobs compile different
  things (`vet`/`build` vs. the `-race` objects), so they must not share a key:
  the first to finish would save, the other would never be stored.
  `restore-keys` falls back to the job's previous entry after a `go.sum`
  change.
- **npm**: `setup-node`'s own cache, keyed on `webui/package-lock.json`.

GitHub lets a run restore caches saved on **its own branch or the base
branch** only. So:

- a PR restores what a push on `main` saved; a PR never sees another PR's
  cache;
- a PR that starts before the `main` run that follows a merge has saved its
  cache misses it and runs cold (this is what happened to the first PR runs);
- an entry is only written on a miss (exact-key hit = no save). On `main` the
  entry for a given `go.sum` is therefore the one saved by the first `main`
  run with that `go.sum`: dependencies stay cached, but packages changed since
  then are recompiled and their tests re-run on every later run until
  `go.sum` changes;
- a PR that changes `go.sum` misses the exact key, restores `main`'s previous
  entry via `restore-keys`, and saves its own entry on its branch.

### CI timings

Measured with `gh run view <id> --json jobs` (step start/end, 1 s resolution).
**Cold** = no Go cache restored: the first run after `go.sum` or the Go
version changes, a PR whose base branch has no entry yet (e.g. it started
before `main` saved one), or an entry evicted (GitHub keeps 10 GB per repo,
evicting least recently used; each per-job Go entry is ~0.5 GB, the old
single setup-go entry was 1.2 GB).

| Step | Before, cold (3 runs) | Before, warm | After, cold (2 runs) | After, warm |
|---|---|---|---|---|
| Go + Node setup (incl. cache restore) | 11–13 s | 35 s | 9–13 s | 14–17 s |
| Install Task | 47–71 s (`go install`) | 2 s | <1 s (in setup) | <1 s (in setup) |
| `task webui:build` | 10–14 s | 9 s | 9–12 s (each job) | 8–13 s (each job) |
| `task vet` | 56–92 s | 1 s | 80–100 s (`lint-build`) | 0 s |
| `task build` | 3 s | 3 s | 3–4 s (`lint-build`) | 3 s |
| `task test:race` | 119–175 s | 3 s | 139–178 s (`test`) | 1 s |
| post: cache save | 10–15 s | 0 s | 6–7 s | 0–1 s |
| **Wall-clock** | **4 min 29 – 6 min 32** | **59 s** | **2 min 57 – 3 min 35** | **40 s** |

Runs: before cold 47427704897, 47428807606, 47429073138; before warm
47430203899 (`main`). A PR restoring `main`'s cache (Task binary already, one
job): 47431712618, 1 min 38, of which 22 s cache restore and 49 s of
`test:race` (packages changed since `main`'s entry was saved). After cold:
47432036916, 47432591231 (the second one forced cold by a temporary
cache-key change on the PR branch, reverted). After warm: 47433333384
(restoring the PR branch's own entries; ~480 MB per job).

What still bounds a cold run is the `test` job: compiling every dependency
with `-race` (~100–130 s). `internal/centralserver`'s tests used to add 39–47 s
under `-race` (bcrypt at its default cost); with test accounts hashed at
`bcrypt.MinCost` (see [Local timings](#local-timings)) that share is gone
(numbers below).
The `lint-build` job finishes ~1 min earlier.

`internal/centralserver` under `-race` in CI, the one figure that compares
across cache states: 62 s before (`main` run 47434522853), 4.9 s after
(PR run 47435971013). The `test` job totals differ mostly by cache state:
`main`'s run was a Go cache miss (job 3 min 49 s, `task test:race` 3 min
16 s); the PR's run restored `main`'s entry (job 46 s, `task test:race`
10 s, re-running only the packages changed since that entry was saved).

## Clean-tree guard (`task check:clean`)

The last step of both CI jobs is `task check:clean`: it runs
`git status --porcelain` and fails if anything is listed, i.e. if a build or
check modified or deleted a tracked file or left an untracked file that is not
ignored. The job log then shows the offending paths, followed by an error
annotation: "a build or check modified tracked files: run the same task
locally and commit or ignore the result".

Build output must therefore either be committed or ignored. In particular
`internal/centralserver/ui/` (written by `task webui:build`, which Vite empties
and recreates) is ignored as a whole and holds no tracked file: `//go:embed`
skips dot-files, so a placeholder such as a `.gitkeep` would not make Go
compile without the built webui anyway.

Locally, `task check:clean` runs the same test on demand. It is deliberately
not part of `task check`: a work tree is often dirty on purpose while you work.
Run it after `task check` on a committed tree to reproduce the CI step.

## Claude Code hooks (`.claude/settings.json`)

Committed, so they also apply in the worktrees of child sessions. Scripts live
in `.claude/hooks/` (POSIX `sh`; they use `jq`, or `python3` if `jq` is
missing, to read the hook JSON from stdin).

- **`gofmt-edited.sh`** (PostToolUse on Edit/Write/MultiEdit): runs `gofmt -w`
  on the edited file when it ends in `.go`. Silent, never blocks.
- **`block-commit-on-main.sh`** (PreToolUse on Bash): refuses (exit 2) a
  command that runs `git commit` when the branch checked out in the directory
  the commit runs in is `main`. It follows `cd <dir>` segments of compound
  commands and `git -C <dir>`, so a worktree or scratch clone is judged on its
  own branch. Work happens on a branch cut from `origin/main`.

### How the commit hook recognizes a commit

A command that only *mentions* the words (an `echo`, a `grep` pattern, a
`--body` text, a heredoc writing notes) is not a commit. The rule:

1. Data is set aside first: the content of `'...'` and `"..."` strings stays
   part of its word but can no longer split words or end a segment; heredoc
   bodies (`<<WORD`, `<<'WORD'`, `<<"WORD"`, `<<-WORD`, up to the delimiter
   line) and `# comments` are dropped.
2. What is left is split into simple commands on `&&`, `||`, `;`, `|`, `&`,
   `(`, `)`, backticks and newlines, so `( git commit )` and
   `$(git commit)` count as commits.
3. A segment is a commit when its command word is `git` (or a path ending in
   `/git`), after optional `VAR=value` assignments and the reserved words
   `!`, `{`, `if`, `then`, `else`, `elif`, `do`, `while`, `until`, `time`,
   followed by optional global options (`-C <dir>`, `-c <key=value>`,
   `--no-pager`, ...), then the word `commit`. `commit-tree` and
   `commit-graph` are not commits.
4. `cd <dir>` (absolute, relative or `~`) moves the following segments;
   `git -C <dir>` overrides the directory for that one command.

Known limitations — the hook is a guard against accidents, not a security
boundary. It does not see a commit run through `eval`, `sh -c '...'`/`bash -c`,
`xargs`, `env`, `sudo`, `command`/`exec`, an alias or a shell function, a
command or directory built from variables (`$GIT commit`, `cd "$DIR"`), a
`"$(git commit)"` substitution inside double quotes, or a script file. A `cd`
inside a subshell still counts after the subshell ends, and an arithmetic
`<<` (`$((1<<2))`) is read as a heredoc.

`task test:hooks` (in `task check` and the `lint-build` CI job) runs
`.claude/hooks/test-block-commit-on-main.sh`: it creates a throwaway repo on
`main` and one on another branch in a temp directory, feeds each case to the
hook as hook JSON on stdin, and fails listing every wrong verdict. The whole
table runs with `jq`; a subset runs again with `jq` removed from `PATH` to
cover the `python3` fallback. To test another copy of the hook, pass its path:
`sh .claude/hooks/test-block-commit-on-main.sh path/to/hook.sh`. A new false
positive or miss goes into the table first.

They only apply to Claude's tool calls: a commit from your own terminal is not
affected, and nothing here is a Git hook or a branch protection.

### Bypassing them for a deliberate case

- Commit on `main` on purpose: start Claude Code with
  `CLAUDE_ALLOW_MAIN_COMMIT=1 claude`, or commit from your own terminal.
- Disable the gofmt hook: `CLAUDE_HOOKS_OFF=1`.
