# bot-sessions

bot-sessions is a workflow for coding with Claude Code. Each change goes from an issue to a plan, then to code and a merged pull request. Run `bot-sessions <command> -h` for a command's flags and details.

```mermaid
flowchart TD
    draft["Draft an issue<br>bot-sessions issue draft"] --> plan["Plan the issue<br>bot-sessions start N"]
    plan -- "ask for changes" --> plan
    plan -- "accept the plan" --> build["Approve and build the plan<br>bot-sessions build N"]
    build --> review["Review the build<br>bot-sessions review N"]
    review --> merge["Merge after review<br>bot-sessions merge N"]
    merge --> prune["Clean up<br>bot-sessions prune"]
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

## Approve and build the plan
```sh
bot-sessions build N
```

## Review the build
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

## Restart a session
```sh
bot-sessions restart N
```
