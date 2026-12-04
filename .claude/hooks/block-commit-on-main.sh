#!/bin/sh
# PreToolUse (Bash): refuse `git commit` while the checked-out branch is main.
# The branch is read from the directory the command will run in, honouring a
# leading `cd <dir> &&` in compound commands, so worktrees and scratch clones
# are judged on their own branch.
# Bypass for a deliberate case: set CLAUDE_ALLOW_MAIN_COMMIT=1 in the
# environment (e.g. `CLAUDE_ALLOW_MAIN_COMMIT=1 claude`), or commit from your own terminal.
[ -n "$CLAUDE_ALLOW_MAIN_COMMIT" ] && exit 0
input="$(cat)"
# jget <field-path>: read a string field from the hook JSON in $input.
jget() {
  if command -v jq >/dev/null 2>&1; then
    printf '%s' "$input" | jq -r "$1 // empty" 2>/dev/null
  else
    printf '%s' "$input" | python3 -I -c 'import json,sys
d=json.load(sys.stdin)
for k in sys.argv[1].strip(".").split("."):
    d=d.get(k) if isinstance(d,dict) else None
print(d or "")' "$1" 2>/dev/null
  fi
}
cmd="$(jget .tool_input.command)"
cwd="$(jget .cwd)"

# Matches `git commit` and `git -C <dir> commit` as a command word.
is_commit() {
  printf '%s' "$1" | grep -Eq '(^|[^[:alnum:]_./-])git( +-C +[^ ]+)? +commit([^[:alnum:]_-]|$)'
}

is_commit "$cmd" || exit 0

[ -n "$cwd" ] || cwd="$(pwd)"
dir="$cwd"

# Check each segment of the compound command: a `cd X` (or `git -C X`) changes
# the directory the following `git commit` runs in.
check() {
  b="$(git -C "$1" symbolic-ref --short -q HEAD 2>/dev/null)"
  if [ "$b" = "main" ]; then
    echo "Blocked: 'git commit' on branch main (in $1). Work happens on a branch (feat/, fix/, chore/) cut from origin/main: git fetch origin main && git switch -c feat/<name> origin/main. For a deliberate commit on main, run with CLAUDE_ALLOW_MAIN_COMMIT=1." >&2
    exit 2
  fi
}

# Split on &&, ||, ;, newlines and pipes.
printf '%s\n' "$cmd" | sed 's/&&/\n/g; s/||/\n/g; s/;/\n/g; s/|/\n/g' | while IFS= read -r seg; do
  seg="$(printf '%s' "$seg" | sed 's/^[[:space:]]*//')"
  case "$seg" in
    "cd "*)
      t="$(printf '%s' "${seg#cd }" | sed "s/^[\"']//; s/[\"'][[:space:]]*\$//; s/[[:space:]]*\$//")"
      case "$t" in
        /*) dir="$t" ;;
        "~"*) dir="$HOME${t#\~}" ;;
        *) dir="$dir/$t" ;;
      esac
      ;;
    *git*)
      is_commit "$seg" || continue
      d="$dir"
      case "$seg" in
        *"git -C "*) c="$(printf '%s' "$seg" | sed -n 's/.*git -C \([^ ]*\).*/\1/p' | sed "s/[\"']//g")"
          case "$c" in /*) d="$c" ;; ?*) d="$dir/$c" ;; esac ;;
      esac
      check "$d"
      ;;
  esac
done
# The while loop runs in a subshell: propagate its exit status.
exit $?
