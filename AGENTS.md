## Least weight

Weight is what a change adds for someone to maintain: code, files, formats and checks. Each change adds the least weight that does the job.

- Write the code first. Benchmarks, demos and tours come after the code they cover.
- Name the standard tool for the job and start there. Use Markdown for documents, SQL for rules and reports, and the standard library for glue.
- Seed files, generated documents and data count as code. Reuse an existing file format instead of adding one.
- Design the target as if nothing existed. Existing files and checks can be deleted. Say what goes.

## Verify independently

- Check claims before acting on them or repeating them. That includes your assumptions, what you tell the maintainer, and findings from roborev, the tool that reviews each commit.
- Report what the evidence shows and nothing more.
- Tests pass in the scheduled run on `main`. A change stays untested until that run passes on a commit that holds it.
- If you can't verify something, say so.

## Comments

- Comments say why. They leave out what the code does.

## Spending

- Any paid model call needs the maintainer's go-ahead each time.
- A failed scheduled run on `main` starts one draft session without the go-ahead.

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

Commands live in `package main`. Code that wraps one external program or forms its own boundary lives in its own package under `internal/`. The approval hook, which `bot-sessions approval` runs before each shell command in a session, forms its own boundary and lives in `internal/approval`. The chat check in `internal/chatcheck` and the `bot-sessions issue create` prompt in `internal/issueprompt` form their own boundaries too.

### README

The README shows the workflow as a Mermaid diagram before the first step section. Each square box is a session and names the loop inside it. A frame named "any session" holds the plan, build and review sessions. `Finding` is a hexagon. Three rounded nodes, `PR`, `main` and `CI`, mark points outside every session. Three dotted arrows lead to a finding and name the event on each: from the frame to `Finding`, from `main` to `CI`, and from `CI` to `Finding`. Every other arrow carries the command that moves an issue to the next node. The arrow from `Finding` into the draft session is solid. An arrow that goes back a step is dotted. Every other forward arrow is thick. Each step of the workflow gets a section in the README with one code block, one command and at most one sentence. Flags and command details stay in `bot-sessions <command> -h`. The README stays under 100 lines.

### Cutting a release

Only the release pull request changes `CHANGELOG.md`. Feature branches leave it as it is.

An issue whose change breaks a command line people already use gets the `breaking` label next to its type label. `changelog cut` lists it under "Breaking changes", before every other heading.

A change to `internal/cmd/changelog` uses the `docs` type, because the changelog tool is internal and only writes `CHANGELOG.md`.

To cut a release, run `/release <tag>` in Claude Code. The [release skill](.claude/skills/release/SKILL.md) lists every step.
