# bot-sessions

<div align="center">
  <a href="https://github.com/joshwlivingston/bot-sessions/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/joshwlivingston/bot-sessions/ci.yml?label=CI" alt="CI"></a>
  <a href="https://github.com/joshwlivingston/bot-sessions/releases"><img src="https://img.shields.io/github/v/release/joshwlivingston/bot-sessions?include_prereleases" alt="Release"></a>
  <img src="https://img.shields.io/github/go-mod/go-version/joshwlivingston/bot-sessions" alt="Go version">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/joshwlivingston/bot-sessions" alt="License"></a>
</div>

```mermaid
%%{init: {'flowchart': {'nodeSpacing': 50, 'rankSpacing': 50, 'subGraphTitleMargin': {'top': 10, 'bottom': 15}}}}%%

flowchart TD

    main(["main"])
    maintainer{"You"}

    subgraph workflow [" "]
        subgraph Definition ["1. Scope"]
            draft["Draft"]
            issue(["Issue"])
            plan["Plan"]
        end

        subgraph Execution ["2. Execution"]
            build["Build"]
            pr(["PR"])
            review["Review"]
        end
    end

    %% Happy path (must come before maintainer edges so DFS breaks review ==> main)
    review e006@==> main
    draft e001@==> issue
    issue e002@==> plan
    build e004@==> pr
    pr e005@==> review
    plan e003@==> build
    

    %% Restarts
    main e110@==> draft
    review e101@-.-> build
    review e102@-.-> plan
    review e104@-.-> draft
    build e103@-.-> plan
    build e105@-.-> draft
    plan e106@-.-> draft

    %% Self-loops
    plan e107@-.-> plan
    build e108@-.-> build
    review e109@-.-> review

    %% Entry points from You (ordered longest-span first to fan cleanly down the left)
    maintainer==>|review| review
    maintainer==>|build| build
    maintainer==>|plan| plan
    maintainer==>|draft| draft

    %% Invisible anchor: forces You to rank 0 so initOrder places the fan left of main
    maintainer ~~~ main

    %% Styling
    classDef sessionNode fill:#1f6feb22,stroke:#1f6feb,stroke-width:2px
    classDef ghNode fill:#23863622,stroke:#238636,stroke-width:2px
    class draft,plan,build,review sessionNode
    class issue,pr,main ghNode

    style workflow fill:none,stroke:none
    style Definition fill:#8b949e11,stroke:none
    style Execution fill:#8b949e11,stroke:none

    %% Mute restart and self-loop lines (indices 6-15; invisible link is index 20)
    linkStyle 6,7,8,9,10,11,12,13,14,15 stroke-opacity:0.35,stroke-width:1.5px

    %% Animations
    e001@{ animation: slow }
    e002@{ animation: slow }
    e003@{ animation: slow }
    e004@{ animation: slow }
    e005@{ animation: slow }
    e006@{ animation: slow }
    e101@{ animation: slow }
    e102@{ animation: slow }
    e103@{ animation: slow }
    e104@{ animation: slow }
    e105@{ animation: slow }
    e106@{ animation: slow }
    e107@{ animation: slow }
    e108@{ animation: slow }
    e109@{ animation: slow }
    e110@{ animation: slow }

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

Each session runs in tmux. On Windows, install [psmux](https://github.com/psmux/psmux), which provides the `tmux` command, with `winget install psmux`.

## Supported agents

| Agent | Minimum version | Install | Get started |
|---|---|---|---|
| Claude Code | 2.1.332 | [Setup page](https://code.claude.com/docs/en/setup) | `bot-sessions setup` |
| Codex CLI | 0.176.0 | [CLI page](https://developers.openai.com/codex/cli/) | `bot-sessions setup --agent codex` |

## Get started
```sh
bot-sessions setup
```

## Run the next step
```sh
bot-sessions N
```

This command runs whichever of plan, build, review, merge and end comes next for issue N.

## Watch a session
```sh
bot-sessions attach N
```

This command shows issue N's session in your terminal.

## Resume a session
```sh
bot-sessions resume N
```

This command continues issue N's latest session and its conversation, after `bot-sessions end N` or a restart of your machine.

## Prompts in a session

A Claude Code session that bot-sessions starts can ask you for a decision in four ways:

- The run tool asks before a bot-sessions command runs. You answer in the Claude app.
- The agent asks a question with `AskUserQuestion`. You answer in the Claude app.
- Claude Code's auto permission mode blocks a call. The agent names the command and the reason in chat, and you answer its question in the Claude app.
- A prompt shows only in the session's terminal, which `bot-sessions attach N` shows. Claude Code refuses the call after its countdown, and the agent asks you in the Claude app.
