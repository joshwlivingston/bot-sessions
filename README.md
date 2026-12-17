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
    subgraph top [" "]
        direction LR
        draft["Draft"]
        issue(["Issue"])
        plan["Plan"]
    end

    subgraph bottom [" "]
        direction RL
        build["Build"]
        pr(["PR"])
        review["Review"]
        main(["main"])
    end

    %% Happy path
    draft e1@==>|issue create| issue
    issue e2@==>|plan| plan
    plan e3@==>|build| build
    build e4@==>|submit| pr
    pr e5@==>|review| review
    review e6@==>|merge| main
    main e7@==>|draft| draft

    e1@{ animation: slow }
    e2@{ animation: slow }
    e3@{ animation: slow }
    e4@{ animation: slow }
    e5@{ animation: slow }
    e6@{ animation: slow }
    e7@{ animation: slow }

    %% Restarts
    review e8@-.->|restart -m build| build
    review e9@-.->|restart -m plan| plan
    build e10@-.->|restart -m plan| plan
    review e11@-.->|draft| draft
    build e12@-.->|draft| draft
    plan e13@-.->|draft| draft

    e8@{ animation: slow }
    e9@{ animation: slow }
    e10@{ animation: slow }
    e11@{ animation: slow }
    e12@{ animation: slow }
    e13@{ animation: slow }

    %% Github light/dark mode-friendly styling
    classDef sessionNode fill:#1f6feb22,stroke:#1f6feb,stroke-width:2px
    classDef ghNode fill:#23863622,stroke:#238636,stroke-width:2px
    class draft,plan,build,review sessionNode
    class issue,gh_plan,pr,main ghNode
    style top fill:none,stroke:none
    style bottom fill:none,stroke:none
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
