# Shared rules of each release

`bot-sessions sync` merges the shared rules into `AGENTS.md`. The merge uses the rules of the version that wrote the rules block as its base, and it reads them from this folder.

Before you tag a release `vX.Y.Z`, copy `rules.md` to `rules/vX.Y.Z.md` and commit the copy. The release workflow fails when the tag's copy is missing or differs from `rules.md`.
