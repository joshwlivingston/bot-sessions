## Least weight

Weight is what a change adds for someone to maintain: code, files, formats and checks. Each change adds the least weight that does the job.

- Write the code first. Benchmarks, demos and tours come after the code they cover.
- Name the standard tool for the job and start there. Use Markdown for documents, SQL for rules and reports, and the standard library for glue.
- Seed files, generated documents and data count as code. Reuse an existing file format instead of adding one.
- Design the target as if nothing existed. Existing files and checks can be deleted. Say what goes.

## Verify independently

- Check claims before acting on them or repeating them. That includes your assumptions, what you tell the maintainer, and findings from roborev, the tool that reviews each commit.
- Report what the evidence shows and nothing more.
- Tests pass in the CI run on `main`. A change stays untested until that run passes on a commit that holds it.
- If you can't verify something, say so.

## Comments

- Comments say why. They leave out what the code does.

## Proofreading

When asked to proofread a file:

- Start with a TODO list, one item per top-level section.
- Work paragraph by paragraph.
- Fix spelling, grammar and small problems without asking.
- Mark unclear or ambiguous sentences with a FIXME comment.
- Report only what you changed.

## This project

Rules for this repository go in this section.

### Code layout

Commands live in `package main`. Code that wraps one external program or forms its own boundary lives in its own package under `internal/`. The approval hook, which `bot-sessions approval` runs before each call of the run tool in a Claude Code session, forms its own boundary and lives in `internal/approval`. The bot-sessions MCP server, whose run tool runs each protected bot-sessions command in a session, forms its own boundary and lives in `internal/approvalserver`. The chat check in `internal/chatcheck` and the `bot-sessions issue` prompt in `internal/issueprompt` form their own boundaries too. The local copy of GitHub, one SQLite database that bot-sessions reads instead of GitHub, forms its own boundary and lives in `internal/ghcopy`.

### README

The README shows the workflow as a Mermaid diagram before the Install section. After Install and Supported agents, the README has a Quickstart section and no other sections. Quickstart has one command section each for `bot-sessions draft`, `bot-sessions N` and `bot-sessions status`, in that order. Each command section has its own heading and one code block with its command, and leaves out prose. The Supported agents table names `bot-sessions setup`. Flags and command details stay in `bot-sessions <command> -h`. README.md has at most 70 lines, leaving out the Mermaid block with its fences and the Supported agents table.

### Cutting a release

Only the release pull request changes `CHANGELOG.md`. Feature branches leave it as it is.

An issue whose change breaks a command line people already use gets the `breaking` label next to its type label. `bot-sessions release` lists it under "Breaking changes", before every other heading.

To cut a release, run `bot-sessions release <tag>`. It cuts the section and opens the release session, which opens the release pull request. After the pull request merges, run the same command again to tag the merge commit. `bot-sessions release -h` describes each stage.
