# bot-sessions

bot-sessions is a command-line program for coding with Claude Code. Each change goes from an issue to a plan, then to code and a merged pull request. In a command that takes N, N is the GitHub issue's number. Run `bot-sessions <command> -h` for a command's flags and details.

```mermaid
flowchart TD
    subgraph any["any session"]
    plan
    build
    review
    end
    any -. "finds" .-> finding{{Finding}} -- "issue draft" --> draft
    main([main]) -. "scheduled run" .-> ci([CI]) -. "fails" .-> finding
    draft["Draft<br>↻ answer questions"] == "plan N" ==> plan
    plan["Plan<br>↻ ask for changes"] == "build N" ==> build
    build["Build<br>↻ fix roborev findings"] == "review N" ==> review
    review["Review<br>↻ fix findings"] == "merge N" ==> main
    review -. "restart --mode build N" .-> build
    build & review -. "restart --mode plan N" .-> plan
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
bot-sessions issue draft "The README skips the install step."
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
