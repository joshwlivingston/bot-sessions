# bot-sessions:begin
if command -v bot-sessions >/dev/null 2>&1; then bot-sessions check || exit 1; else echo "bot-sessions is not installed; skipping bot-sessions check" >&2; fi
# bot-sessions:end
