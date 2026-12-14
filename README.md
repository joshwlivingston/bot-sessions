# bot-sessions

bot-sessions is a command-line program for coding with Claude Code. Each change goes from an issue to a plan, then to code and a merged pull request. In a command that takes N, N is the GitHub issue's number. Run `bot-sessions <command> -h` for a command's flags and details.

```mermaid
flowchart LR
    draft["draft<br>↻ answers questions"] -- "start N" --> plan["plan<br>↻ takes changes"]
    plan -- "build N" --> build["build<br>↻ fixes roborev findings"]
    build -- "review N" --> review["review<br>↻ fixes findings"]
    build -. "restart --mode plan N" .-> plan
    review -. "restart --mode build N" .-> build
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
bot-sessions start N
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

## Clean up
```sh
bot-sessions prune
```
