#!/bin/sh
# PostToolUse (Edit|Write|MultiEdit): gofmt -w the edited .go file.
# Silent on success and never blocks (always exits 0).
# Bypass: set CLAUDE_HOOKS_OFF=1 in the environment.
[ -n "$CLAUDE_HOOKS_OFF" ] && exit 0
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
file="$(jget .tool_input.file_path)"
case "$file" in
  *.go) [ -f "$file" ] && command -v gofmt >/dev/null 2>&1 && gofmt -w "$file" >/dev/null 2>&1 ;;
esac
exit 0
