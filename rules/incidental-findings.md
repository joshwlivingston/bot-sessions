## Incidental findings

Found an unrelated bug, gap or improvement? Run `bot-sessions issue draft "<finding>"` now. For a longer finding, write it to a file outside the repository and run `bot-sessions issue draft --file <path>`. Name the evidence, such as files, commands and output. The command opens a new session that drafts an issue, or a set of linked issues, and files them. Keep working. Don't fix it on this branch. Don't save it for the end.

- This includes warnings and failing checks already on `{baseBranch}`.
- When CI or a check fails, report the cause and the options first. Don't change pinned versions, dependencies or scope to make it pass. Fix workflow typos and syntax errors directly.
