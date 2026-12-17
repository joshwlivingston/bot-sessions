# bot-sessions

<div align="center">
    <a href="https://github.com/joshwlivingston/bot-sessions/actions/workflows/test.yml"><img src="https://img.shields.io/github/actions/workflow/status/joshwlivingston/bot-sessions/test.yml?label=CI" alt="CI"></a>
  <a href="https://github.com/joshwlivingston/bot-sessions/releases"><img src="https://img.shields.io/github/v/release/joshwlivingston/bot-sessions?include_prereleases" alt="Release"></a>
  <img src="https://img.shields.io/github/go-mod/go-version/joshwlivingston/bot-sessions" alt="Go version">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/joshwlivingston/bot-sessions" alt="License"></a>
</div>

bot-sessions is a CLI for managing agentic development cycles.

```mermaid
flowchart TD
    subgraph sessions[" "]
    draft
    plan
    build
    review
    end

    issue(["Issue #N"]) == "plan N" ==> plan
    plan["Plan"] == "build N"  ==> build
    build["Build"] == "review N"  ==> review
    review["Review"] == "submit N"  ==> pr
    pr(["PR #P"]) == "merge [N|P]"  ==> main
    main([main]) == "draft"  ==> draft
    draft["Draft"] == "issue create"  ==> issue
   
    review -. "restart -m build" .-> build
    review & build -. "restart -m plan" .-> plan
    review & build & plan -. "draft" .-> draft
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

## Merge after review
```sh
bot-sessions merge N
```

## Go back a step
```sh
bot-sessions restart --mode plan N --reason "The plan misses the Windows case."
```

## Clean up
```sh
bot-sessions prune
```
