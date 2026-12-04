#!/bin/sh
# Test table for block-commit-on-main.sh (run by `task test:hooks`).
#
# Creates, in a temp directory, a throwaway repo on `main` ($M) and one on
# another branch ($B), feeds each case to the hook as PreToolUse hook JSON on
# stdin, and checks the verdict: "block" = exit 2, "allow" = exit 0 (anything
# else is wrong). The table runs with jq; a subset runs again with the
# python3 fallback (PATH reduced to a directory of symlinks that has no jq) --
# a subset only because python3 costs ~30 ms per start, twice per case.
# Prints one line per case and exits 1 listing every wrong verdict.
#
# Usage: test-block-commit-on-main.sh [path/to/hook.sh]   (default: the sibling hook)
set -u
here="$(cd "$(dirname "$0")" && pwd)"
hook="${1:-$here/block-commit-on-main.sh}"
[ -f "$hook" ] || { echo "hook not found: $hook" >&2; exit 1; }
case "$hook" in /*) ;; *) hook="$(pwd)/$hook" ;; esac

command -v python3 >/dev/null 2>&1 || { echo "python3 is required" >&2; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "jq is required" >&2; exit 1; }

tmp="$(mktemp -d "${TMPDIR:-/tmp}/hooktest.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT INT TERM
M="$tmp/main-repo"
B="$tmp/branch-repo"
git init -q "$M" && git -C "$M" symbolic-ref HEAD refs/heads/main
git init -q "$B" && git -C "$B" symbolic-ref HEAD refs/heads/feature

# PATH without jq, for the python3 fallback run.
nojq="$tmp/nojq-bin"
mkdir "$nojq"
for t in sh git awk sed tr grep cat python3 env dirname; do
  p="$(command -v "$t" 2>/dev/null)" || continue
  case "$p" in /*) ln -s "$p" "$nojq/$t" ;; esac
done
if PATH="$nojq" command -v jq >/dev/null 2>&1; then
  echo "setup error: jq still on the reduced PATH" >&2; exit 1
fi

# The two words are written apart below only so that this file stays easy to
# grep; the hook sees them joined.
GC="git"" commit"

failures=""
mode=""
# run_case <expect: block|allow> <cwd> <name> <command> [VAR=value]
run_case() {
  expect="$1"; cwd="$2"; name="$3"; command="$4"; extra="${5:-}"
  json="$(jq -cn --arg cwd "$cwd" --arg c "$command" '{hook_event_name: "PreToolUse", tool_name: "Bash", cwd: $cwd, tool_input: {command: $c}}')"
  if [ "$mode" = python3 ]; then
    printf '%s' "$json" | env -i HOME="$tmp" PATH="$nojq" $extra sh "$hook" >/dev/null 2>&1
  else
    printf '%s' "$json" | env -i HOME="$tmp" PATH="$PATH" $extra sh "$hook" >/dev/null 2>&1
  fi
  rc=$?
  case "$rc" in 2) got=block ;; 0) got=allow ;; *) got="exit-$rc" ;; esac
  if [ "$got" = "$expect" ]; then
    printf 'ok     %-7s %-6s %s\n' "$mode" "$expect" "$name"
  else
    printf 'WRONG  %-7s %-6s %s (got %s)\n' "$mode" "$expect" "$name" "$got"
    failures="$failures
  [$mode] $name: expected $expect, got $got"
  fi
}

TAB="$(printf '\t')"

table() {
  # --- The nine cases replayed by the orchestrator (cwd on main). ---
  run_case block "$M" "plain commit" "$GC -m x"
  run_case block "$M" "git -C <main repo> commit" "git -C $M commit -m x"
  run_case block "$M" "cd <main repo> && commit" "cd $M && $GC -m x"
  run_case block "$M" "FOO=1 commit" "FOO=1 $GC -m x"
  run_case allow "$M" "commit-tree" "git commit-tree HEAD^{tree}"
  run_case allow "$M" "heredoc body mentions the words" "cat >> notes.md <<'EOF'
Never run \`$GC -a\` on main.
EOF"
  run_case allow "$M" "echo the words" "echo \"never $GC on main\""
  run_case allow "$M" "grep the words" "grep -rn '$GC' docs"
  run_case allow "$M" "gh pr create --body with the words" "gh pr create --title t --body \"run $GC after\""

  # --- Quoting, heredocs, comments. ---
  run_case allow "$M" "quoted separator: echo \"a; <words>\"" "echo \"a; $GC\""
  run_case allow "$M" "quoted separators everywhere" "echo 'x && $GC' | grep \"y || $GC\""
  run_case allow "$M" "<<-EOF heredoc, tab-indented delimiter" "if true; then
${TAB}cat <<-EOF > f
${TAB}$GC -m x
${TAB}EOF
fi"
  run_case allow "$M" "<<\"EOF\" heredoc" "cat <<\"EOF\" > f
$GC -m x; echo \$x
EOF"
  run_case block "$M" "commit after a heredoc ends" "cat <<EOF > f
just text
EOF
$GC -m x"
  run_case allow "$M" "comment mentions the words" "echo hi # $GC on main is blocked"
  run_case allow "$M" "commit message mentions a separator" "git log --grep='fix; $GC'"
  run_case allow "$M" "commit-graph" "git commit-graph write"
  run_case allow "$M" "variable assignment holding the words" "msg=\"$GC\"; echo \$msg"

  # --- Real commits written in other ways. ---
  run_case block "$M" "git -c user.name=x commit" "git -c user.name=x commit -m x"
  run_case block "$M" "git --no-pager commit" "git --no-pager commit -m x"
  run_case block "$M" "global options combined" "git -c a=b --no-pager -C $M commit -m x"
  run_case block "$M" "commit with a quoted separator in the message" "git add . && $GC -m \"wip; more\""
  run_case block "$M" "commit on a second line" "git add .
$GC -m x"
  run_case block "$M" "commit after ;" "git status; $GC -m x"
  run_case block "$M" "commit in a pipeline" "$GC -m x | tee log"
  run_case block "$M" "subshell ( <commit> )" "( $GC -m x )"
  run_case block "$M" "command substitution \$( <commit> )" "echo \$($GC -m x)"
  run_case block "$M" "if ...; then <commit>; fi" "if true; then $GC -m x; fi"
  run_case block "$M" "absolute path to git" "/usr/bin/git commit -m x"

  # --- Which directory the commit runs in. ---
  run_case allow "$B" "commit on another branch" "$GC -m x"
  run_case allow "$M" "cd <branch repo> && commit" "cd $B && $GC -m x"
  run_case block "$B" "cd <main repo> && commit" "cd $M && $GC -m x"
  run_case block "$B" "cd \"<main repo>\" (quoted) && commit" "cd \"$M\" && $GC -m x"
  run_case block "$tmp" "cd <relative main repo> && commit" "cd main-repo && $GC -m x"
  run_case allow "$tmp" "cd <relative branch repo> && commit" "cd branch-repo && $GC -m x"
  run_case block "$B" "cd ~/<main repo> && commit" "cd ~/main-repo && $GC -m x"
  run_case block "$B" "git -C <main repo> commit from a branch repo" "git -C $M commit -m x"
  run_case allow "$M" "git -C <branch repo> commit from main" "git -C $B commit -m x"

  # --- Bypass. ---
  run_case allow "$M" "CLAUDE_ALLOW_MAIN_COMMIT=1" "$GC -m x" CLAUDE_ALLOW_MAIN_COMMIT=1
}

# The python3 fallback only changes how the JSON is read: a few cases of each kind.
fallback_table() {
  run_case block "$M" "plain commit" "$GC -m x"
  run_case allow "$M" "heredoc body mentions the words" "cat >> notes.md <<'EOF'
Never run \`$GC -a\` on main.
EOF"
  run_case allow "$M" "echo the words" "echo \"never $GC on main\""
  run_case allow "$M" "cd <branch repo> && commit" "cd $B && $GC -m x"
  run_case block "$B" "cd <main repo> && commit" "cd $M && $GC -m x"
  run_case allow "$M" "CLAUDE_ALLOW_MAIN_COMMIT=1" "$GC -m x" CLAUDE_ALLOW_MAIN_COMMIT=1
}

mode=jq; table
mode=python3; fallback_table

if [ -n "$failures" ]; then
  echo "FAIL: wrong verdicts:$failures"
  exit 1
fi
echo "PASS: every verdict right (jq, and python3 fallback subset)."
