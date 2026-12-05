# Shared rules of each release

`bot-sessions sync` merges the shared rules into `AGENTS.md`. The merge uses the rules of the version that wrote the rules block as its base, and it reads them from this folder.

The release workflow fills this folder before it builds. For each published release `vX.Y.Z` and for the tag being released, it writes that tag's `rules.md` to `rules/vX.Y.Z.md`. Git ignores those files. To release, push the tag.
