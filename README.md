# bot-sessions

<div align="center">
  <a href="https://github.com/joshwlivingston/bot-sessions/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/joshwlivingston/bot-sessions/ci.yml?label=CI" alt="CI"></a>
  <a href="https://github.com/joshwlivingston/bot-sessions/releases"><img src="https://img.shields.io/github/v/release/joshwlivingston/bot-sessions?include_prereleases" alt="Release"></a>
  <img src="https://img.shields.io/github/go-mod/go-version/joshwlivingston/bot-sessions" alt="Go version">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/joshwlivingston/bot-sessions" alt="License"></a>
</div>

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
    draft e01@==>|issue create| issue
    issue e02@==>|plan| plan
    plan e03@==>|build| build
    build e04@==>|submit| pr
    pr e05@==>|review| review
    review e06@==>|merge| main
    main e07@==>|draft| draft

    %% Restarts
    review e08@-.->|restart -m build| build
    review e09@-.->|restart -m plan| plan
    build e10@-.->|restart -m plan| plan
    review e11@-.->|draft| draft
    build e12@-.->|draft| draft
    plan e13@-.->|draft| draft

    %% Github light/dark mode-friendly styling
    classDef sessionNode fill:#1f6feb22,stroke:#1f6feb,stroke-width:2px
    classDef ghNode fill:#23863622,stroke:#238636,stroke-width:2px
    class draft,plan,build,review sessionNode
    class issue,gh_plan,pr,main ghNode
    style top fill:none,stroke:none
    style bottom fill:none,stroke:none

    %% Animations
    e01@{ animation: slow }
    e02@{ animation: slow }
    e03@{ animation: slow }
    e04@{ animation: slow }
    e05@{ animation: slow }
    e06@{ animation: slow }
    e07@{ animation: slow }
    e08@{ animation: slow }
    e09@{ animation: slow }
    e10@{ animation: slow }
    e11@{ animation: slow }
    e12@{ animation: slow }
    e13@{ animation: slow }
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

## Get started
```sh
bot-sessions setup
```

## Run the next step
```sh
bot-sessions N
```

This command runs whichever of plan, build, review, merge and end comes next for issue N.
