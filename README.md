# bot-sessions

<div align="center">
    <a href="https://github.com/joshwlivingston/bot-sessions/actions/workflows/test.yml"><img src="https://img.shields.io/github/actions/workflow/status/joshwlivingston/bot-sessions/test.yml?label=CI" alt="CI"></a>
  <a href="https://github.com/joshwlivingston/bot-sessions/releases"><img src="https://img.shields.io/github/v/release/joshwlivingston/bot-sessions?include_prereleases" alt="Release"></a>
  <img src="https://img.shields.io/github/go-mod/go-version/joshwlivingston/bot-sessions" alt="Go version">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/joshwlivingston/bot-sessions" alt="License"></a>
</div>

bot-sessions is a command-line program for coding with Claude Code. Each change goes from an issue to a plan, then to code and a merged pull request. In a command that takes N, N is the GitHub issue's number. Run `bot-sessions <command> -h` for a command's flags and details.

```mermaid
flowchart BT
    subgraph any[" "]
    draft
    subgraph workflow[" "]
    plan
    subgraph builder[" "]
    build
    review
    end
    end
    end
    plan["Plan"] == "save N" ==> plan_
    plan_(["Plan"]) == "build N" ==> build
    build["Build"] == "submit N" ==> pr
    pr([PR]) == "review N" ==> review
    review["Review"] == "merge N" ==> main
    draft["Draft"] == "issue create" ==> issue
    issue(["Issue N"]) == "plan N" ==> plan
    workflow -. "draft" .-> draft
    plan -. "restart N" .-> plan
    build -. "restart N" .-> build
    review -. "restart N" .-> review
    review -. "restart -m build N" .-> build
    builder -. "restart -m plan N" .-> plan
    main([main]) -. "test --draft" .-> draft
    main == "draft" ==> draft
```

## Install

Linux or macOS:
```sh
curl -fsSL https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.sh | sh
```
Windows (PowerShell):
```powershell
irm https://raw.githubusercontent.com/joshwlivingston/bot-sessions/main/install.ps1 | iex
```

## Check your setup
```sh
bot-sessions doctor
```
`bot-sessions doctor -h` describes the GitHub tokens for bot-sessions and its sessions.

## Draft an issue
```sh
bot-sessions draft "The README skips the install step."
```

## Plan the issue
```sh
bot-sessions plan N
```

## Build the plan
```sh
bot-sessions build N
```

## Review the branch
```sh
bot-sessions review N
```

## Submit the pull request
```sh
bot-sessions submit N
```
You run this command in a terminal after the review session shows the pull request's title and body.

## Merge after review
```sh
bot-sessions merge N
```

## Go back a step
```sh
bot-sessions restart --mode plan N --reason "The plan misses the Windows case."
```
A session runs this command itself after you approve it, and `--fresh` starts over from the default branch.

## Clean up
```sh
bot-sessions prune
```
