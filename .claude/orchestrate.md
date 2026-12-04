# Orchestration notes: configblender

Project notes read by the global `/orchestrate` skill: the configblender-specific rules, under the
headings the skill reads. Everything else comes from the skill and from `CLAUDE.md`.

## Spec

- Name the surface the task touches: resolution engine (`resolve`), `recipe` types, CLI
  (`internal/cli`), central API/service (`internal/centralapi`, `internal/centralserver`), controller +
  CRD, webui. It decides the overlap check and the human check.
- When `CONCEPTION.md` or a `docs/0N-*.md` section settles a point, cite it in the spec instead of
  asking the user: the design is written down.
- Shared contracts count as overlap even when the files differ; two in-flight tasks changing the same
  one: hold the second.
  - the `recipe` types (`Recipe`, `Layer`, `MergeRule`);
  - the central HTTP API (`internal/centralapi`), consumed by `internal/centralclient`, the CLI and the
    webui;
  - the `ConfigBlend` CRD: `api/v1alpha1` and its mirror `deploy/crd/configblend.yaml`.
- One kind cluster (`configblender-mvp`) for the whole machine: at most one running child may use it
  (`task kind:load`, `task crd:install`, the kind round trip). Hold a second one.
- Before writing a verification step, check the real CLI and API surface (`cmd/configblender/main.go`
  usage): Recipe writes (`put`, `rollback`) are local only (`--db`); against `--central-url` the CLI
  reads Recipes and resolves, and manages Git sources (`source put/delete/test`, which need
  source-manager or admin). A brief once asked to verify a remote `put` that does not exist.

## Human check

- Default: yes when the change shows in the webui or changes CLI output; no for engine internals, the
  controller, CI and tooling.
- The child runs its own server (see Brief) with the bootstrap admin `admin` / `devpassword`; the
  user logs in to the webui at the URL the child reports.
- Every `/v1` call needs an identity. To try the CLI against the child's server, the user needs a
  service-account API key in `CONFIGBLENDER_API_KEY`: have the child create one as admin
  (`POST /v1/service-accounts`, admin only) and put it in its report.

## Brief

Add these lines to the brief's `Rules`:

- Never commit on `main`: the committed hook `block-commit-on-main.sh` refuses it (see
  `docs/checks.md`). Never set `CLAUDE_ALLOW_MAIN_COMMIT` to get around it.
- Go through `task`. A fresh worktree has no built webui: run `task webui:build` once before any raw
  `go build/test/vet`, or the `//go:embed ui` fails to compile.
- Use the project agents when the work sits in one scope: `go-backend`, `k8s-controller`, `webui`.
- Do not use `task dev:server`: it is pinned to `:8091` and `/tmp/configblender-dev`, shared by every
  session. Run your own instance from the worktree, after checking the port is free
  (`lsof -i :<port>`):
  `CONFIGBLENDER_ADMIN_USER=admin CONFIGBLENDER_ADMIN_PASSWORD=devpassword go run ./cmd/server --recipe-db <scratch dir>/recipes.db --addr :<free port>`.
- Every `/v1` endpoint needs an identity: a session (login) or a service-account API key sent as
  `Authorization: Bearer` (the CLI and the controller read it from `CONFIGBLENDER_API_KEY`).
- Tests that create accounts open their store with
  `recipesource.WithPasswordHashCost(bcrypt.MinCost)` (or `userdb.WithBcryptCost` for a bare
  `userdb.Store`): bcrypt at default cost makes `-race` runs several times slower.
- Kind cluster: `allowed` or `not allowed` for this task (only one child at a time). When allowed:
  `configblender-mvp` runs real workloads, a controller `my-app/configblender` on `:smoke` images that
  watches every namespace and resolves through `configblender-central/configblender-central`. Test a
  new controller in your own namespace with RBAC restricted to it, scale `my-app/configblender` to 0
  while you test and back to 1 when done, so two controllers never reconcile the same objects. Leave
  the `:smoke` images alone (`task kind:load` loads `:dev` tags): rebuilt from `main`, the controller
  refuses to start in `--central-url` mode without `CONFIGBLENDER_API_KEY`, and that deployment has
  none.
- Wait for CI without ending your turn: run `gh pr checks <n> --watch` in the background and continue
  when it notifies you. A turn ended on a pending run leaves you idle until someone messages you.
- List follow-ups in your report; do not start other sessions. A session started from a child is not
  linked to the orchestrator, never wakes it, and sits on pre-squash commits.

Add to `Done when`: `task check` is green, and both CI jobs are green on the head commit (see Verify).

## Verify

- Required CI jobs (`.github/workflows/ci.yml`, on every PR against `main`), both green on the head
  commit: `lint-build (fmt, webui, vet, build)` and `test (go test -race)`. Each ends with
  `task check:clean`, so a build that dirties the tree fails CI.
- When CI ran, do not re-run `task check` by hand. When it did not (no check in the rollup), run
  `task check` in the child's worktree yourself, after `git -C <worktree> status --short` is empty,
  and report the real result.
- In the diff skim, look for a shared-contract change the brief did not announce (see Spec), and check
  that `api/v1alpha1` and `deploy/crd/configblend.yaml` change together.

## Merge

- Squash merge (the repo's history style). Nothing deploys on merge: no image build, no cluster
  change.
- Copy the child's friction note into `.claude/retro-notes.md` BEFORE merging: auto-archive on PR
  close is on, so the child is archived as soon as its PR merges. The file is local, excluded through
  `.git/info/exclude`. The app then reuses the archived worktree folder for later children under its
  old name.
- Claude Code hooks are loaded from the main checkout (`/Users/malo/dev/configblender`), not from a
  child's worktree. After merging a change to `.claude/settings.json` or `.claude/hooks/`, run
  `git pull --ff-only` in the main checkout, or the hook change does not take effect.
- Run git and cleanup steps one shell command per Bash call; never set `CLAUDE_ALLOW_MAIN_COMMIT`.

## Cleanup

- Server: stop the child's `go run ./cmd/server`, check its port is free (`lsof -i :<port>`), delete
  its scratch Recipe DB directory.
- Kind cluster (a child that used it): delete its own namespace, RBAC and `ConfigBlend` objects (never the CRD, `my-app` uses it), and check
  `my-app/configblender` is back at 1 replica
  (`kubectl --context kind-configblender-mvp -n my-app get deploy configblender`).
