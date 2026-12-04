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
| **`task check`** | `fmt`, `build`, `vet`, `test`, in that order | CI minus `-race`; run before committing |
| `task test:race` | `go test -race ./...` | **on demand only**: CI runs it, `check` does not, to keep the local loop fast. Run it when you touch concurrency |

`build`, `vet`, `test` and `test:race` all depend on `task webui:build`
(`npm ci` + `npm run build`, i.e. `vue-tsc -b && vite build`): `//go:embed ui`
in `internal/centralserver` does not compile without the built webui. That
build is also the only check the webui has (type-check + bundle; no tests, no
linter).

## What CI adds

One workflow, one job, on every pull request targeting `main` and every push
to `main`. In order: `task fmt`, `task webui:build`, `task vet`, `task build`,
`task test:race`. So compared to `task check`:

- the tests run with `-race`;
- it starts from a clean checkout (no stale `bin/`, `node_modules` or embedded
  UI), with Go at the version in `go.mod` and Node at the version in
  `webui/.nvmrc`.

It builds no Docker image, starts no kind cluster, deploys nothing and uses no
secret (`permissions: contents: read`). The kind round trip stays a local,
manual check. Task itself is installed in the job with `go install` at the
version pinned in the workflow (`TASK_VERSION`).

Read a run with `gh pr checks <n>` or `gh run view <id> --log-failed`.

## Claude Code hooks (`.claude/settings.json`)

Committed, so they also apply in the worktrees of child sessions. Scripts live
in `.claude/hooks/` (POSIX `sh`; they use `jq`, or `python3` if `jq` is
missing, to read the hook JSON from stdin).

- **`gofmt-edited.sh`** (PostToolUse on Edit/Write/MultiEdit): runs `gofmt -w`
  on the edited file when it ends in `.go`. Silent, never blocks.
- **`block-commit-on-main.sh`** (PreToolUse on Bash): refuses a command that
  contains `git commit` (or `git -C <dir> commit`) when the branch checked out
  in the directory the command runs in is `main`. It follows `cd <dir> &&`
  segments of compound commands, so a worktree or scratch clone is judged on
  its own branch. Work happens on a branch cut from `origin/main`.

They only apply to Claude's tool calls: a commit from your own terminal is not
affected, and nothing here is a Git hook or a branch protection.

### Bypassing them for a deliberate case

- Commit on `main` on purpose: start Claude Code with
  `CLAUDE_ALLOW_MAIN_COMMIT=1 claude`, or commit from your own terminal.
- Disable the gofmt hook: `CLAUDE_HOOKS_OFF=1`.
