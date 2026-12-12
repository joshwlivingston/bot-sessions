## Least weight

- Write the code first. Benchmarks, demos and tours come after the code they cover.
- Name the standard tool for the job and start there. Use Markdown for documents, SQL for rules and reports, and the standard library for glue.
- Seed files, generated documents and data count as code. A new format is a cost.
- Design the target as if nothing existed. Existing files and checks can be deleted. Say what goes.

## Verify independently

- Check claims before acting on them or repeating them. That includes your assumptions, what you tell the maintainer, and findings from roborev, the tool that reviews each commit.
- Use the real tool: run the tests, render the page, run the code. Don't reason about what it would do.
- Report what the evidence shows and nothing more. A change that CI or a deploy builds first is untested.
- If you can't verify something, say so.

## Comments

- Comments say why. They leave out what the code does.

## Spending

- Any paid model call needs the maintainer's go-ahead each time.

## Proofreading

When asked to proofread a file:

- Start with a TODO list, one item per top-level section.
- Work paragraph by paragraph.
- Fix spelling, grammar and small problems without asking.
- Mark unclear or ambiguous sentences with a FIXME comment.
- Report only what you changed.

## This project

Rules for this repository go here.

### Code layout

Commands live in `package main`. Code that wraps one external program or forms its own boundary lives in its own package under `internal/`. The guard in `internal/guard` is one such package.

### Cutting a release

Only the release pull request changes `CHANGELOG.md`. Feature branches leave it as it is.

An issue whose change breaks a command line people already use gets the `breaking` label next to its type label. `changelog cut` lists it under "Breaking changes", before every other heading.

A change to `internal/cmd/changelog` uses the `docs` type, because the changelog tool is internal and only writes `CHANGELOG.md`.

To cut a release, run `/release <tag>` in Claude Code. The [release skill](.claude/skills/release/SKILL.md) lists every step.
