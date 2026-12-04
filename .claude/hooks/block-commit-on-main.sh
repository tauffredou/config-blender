#!/bin/sh
# PreToolUse (Bash): refuse `git commit` while the checked-out branch is main.
# The branch is read from the directory the command will run in, honouring
# `cd <dir>` segments of compound commands and `git -C <dir>`, so worktrees and
# scratch clones are judged on their own branch.
# Bypass for a deliberate case: set CLAUDE_ALLOW_MAIN_COMMIT=1 in the
# environment (e.g. `CLAUDE_ALLOW_MAIN_COMMIT=1 claude`), or commit from your own terminal.
#
# Detection rule (tests: test-block-commit-on-main.sh, `task test:hooks`):
#   1. Data is set aside first: the content of '...' and "..." strings is kept
#      as part of its word but can no longer split words or segments, heredoc
#      bodies (<<WORD, <<'WORD', <<"WORD", <<-WORD, up to the delimiter line)
#      and `# comments` are dropped.
#   2. What is left is split into simple commands on && || ; | & ( ) ` and
#      newlines.
#   3. A commit is a simple command whose command word is `git` (or a path
#      ending in /git), after optional VAR=value assignments and the reserved
#      words ! { if then else elif do while until time, followed by optional
#      global options (-C <dir>, -c <key=value>, --no-pager, ...), then the word
#      `commit` (so commit-tree / commit-graph are not commits).
#   4. `cd <dir>` (absolute, relative, ~) changes the directory of the
#      segments after it; `git -C <dir>` overrides it for that command.
#
# Known limitations: this is a guard against accidents, not a security
# boundary. It does not see a commit run through eval, sh -c '...', bash -c,
# xargs, env, sudo, command/exec, an alias or a function, a command or
# directory built from variables (`$GIT commit`, `cd "$DIR"`), a
# `"$(git commit)"` substitution inside double quotes, or a script file. A
# `cd` inside a subshell still counts after the subshell ends, and an
# arithmetic `<<` (`$((1<<2))`) is read as a heredoc.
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
# Cheap exit for the common case.
case "$cmd" in *commit*) ;; *) exit 0 ;; esac
cwd="$(jget .cwd)"
[ -n "$cwd" ] || cwd="$(pwd)"

# Steps 1-2: print one simple command per line. Inside quotes, blanks become
# \001 (read back as a space in paths) and separator characters \002, so they
# neither split words nor end a segment.
segments() {
  awk '
function enc(ch) {
  if (ch == " " || ch == "\t") return "\001"
  if (ch ~ /[;&|()`<>#]/) return "\002"
  return ch
}
BEGIN { q = ""; nh = 0; cur = 0; cont = 0 }
{
  line = $0
  if (cur > 0) {                       # inside heredoc bodies
    l = line
    if (hs[cur]) sub(/^\t+/, "", l)
    if (l == hd[cur]) { cur++; if (cur > nh) { cur = 0; nh = 0 } }
    next
  }
  n = length(line); i = 1; o = ""; ws = 1; cont = 0
  while (i <= n) {
    c = substr(line, i, 1)
    if (q == "\047") {                 # single quotes: everything literal
      if (c == "\047") q = ""; else o = o enc(c)
      i++; continue
    }
    if (q == "\"") {
      if (c == "\\") {
        if (i == n) { cont = 1; i++; continue }
        o = o enc(substr(line, i + 1, 1)); i += 2; continue
      }
      if (c == "\"") q = ""; else o = o enc(c)
      i++; continue
    }
    if (c == "\047" || c == "\"") { q = c; ws = 0; i++; continue }
    if (c == "\\") {
      if (i == n) { cont = 1; i++; continue }
      o = o enc(substr(line, i + 1, 1)); i += 2; ws = 0; continue
    }
    if (c == "#" && ws) break          # comment: rest of the line
    if (c == "<" && substr(line, i + 1, 1) == "<" && substr(line, i + 2, 1) != "<") {
      i += 2; strip = 0
      if (substr(line, i, 1) == "-") { strip = 1; i++ }
      while (substr(line, i, 1) == " " || substr(line, i, 1) == "\t") i++
      delim = ""
      while (i <= n) {
        d = substr(line, i, 1)
        if (d ~ /[ \t;&|()<>]/) break
        if (d == "\047" || d == "\"") {
          j = index(substr(line, i + 1), d)
          if (j == 0) { delim = delim substr(line, i + 1); i = n + 1; break }
          delim = delim substr(line, i + 1, j - 1); i += j + 1; continue
        }
        if (d == "\\") { delim = delim substr(line, i + 1, 1); i += 2; continue }
        delim = delim d; i++
      }
      if (delim != "") { nh++; hd[nh] = delim; hs[nh] = strip }
      o = o " "; ws = 1; continue
    }
    if (c ~ /[;&|()`]/) { o = o "\n"; ws = 1; i++; continue }
    if (c == " " || c == "\t") { o = o c; ws = 1; i++; continue }
    o = o c; ws = 0; i++
  }
  if (q != "") { printf "%s\001", o; next }   # newline inside quotes
  if (cont) { printf "%s", o; next }          # backslash-newline
  printf "%s\n", o
  if (nh > 0) cur = 1
}'
}

# resolve <base dir> <target>: the directory `cd <target>` lands in from <base dir>.
resolve() {
  t="$(printf '%s' "$2" | tr '\001' ' ')"
  case "$t" in
    /*) printf '%s' "$t" ;;
    "~") printf '%s' "$HOME" ;;
    "~/"*) printf '%s' "$HOME/${t#\~/}" ;;
    *) printf '%s' "$1/$t" ;;
  esac
}

check() {
  b="$(git -C "$1" symbolic-ref --short -q HEAD 2>/dev/null)"
  if [ "$b" = "main" ]; then
    echo "Blocked: 'git commit' on branch main (in $1). Work happens on a branch (feat/, fix/, chore/) cut from origin/main: git fetch origin main && git switch -c feat/<name> origin/main. For a deliberate commit on main, run with CLAUDE_ALLOW_MAIN_COMMIT=1." >&2
    exit 2
  fi
}

dir="$cwd"
segs="$(printf '%s\n' "$cmd" | segments)"
set -f
# Steps 3-4. The loop reads a heredoc, not a pipe, so it runs in this shell:
# `dir` carries over between segments and `exit 2` in check ends the hook.
while IFS= read -r seg; do
  # shellcheck disable=SC2086 # word splitting on blanks is the point
  set -- $seg
  while [ $# -gt 0 ]; do
    case "$1" in
      [A-Za-z_]*=*)
        case "${1%%=*}" in *[!A-Za-z0-9_]*) break ;; esac
        shift ;;
      '!'|'{'|'}'|if|then|else|elif|do|while|until|time) shift ;;
      *) break ;;
    esac
  done
  [ $# -gt 0 ] || continue
  case "$1" in
    cd)
      shift
      while [ $# -gt 0 ]; do case "$1" in -?*) shift ;; *) break ;; esac; done
      if [ $# -eq 0 ]; then dir="$HOME"; elif [ "$1" != - ]; then dir="$(resolve "$dir" "$1")"; fi
      continue ;;
    git|*/git) shift ;;
    *) continue ;;
  esac
  d="$dir"
  while [ $# -gt 0 ]; do
    case "$1" in
      -C) [ $# -ge 2 ] || break; d="$(resolve "$d" "$2")"; shift 2 ;;
      -c|--git-dir|--work-tree|--namespace|--config-env|--super-prefix) shift; [ $# -gt 0 ] && shift ;;
      -*) shift ;;
      *) break ;;
    esac
  done
  [ "${1-}" = commit ] && check "$d"
done <<EOF
$segs
EOF
exit 0
