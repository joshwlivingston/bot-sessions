## Tests

- New code gets a test.
- Put new tests next to similar ones.
- Keep tests minimal, with few comments.
- Assert on the value or the error itself instead of only success or failure. Add a control that succeeds.
- Prefer snapshots for text a person or model reads. Accept a changed snapshot only after reading the diff.

### Builds and tests

Sessions skip builds and tests on the maintainer's machine, in every language. A build session may build its branch and run the build for a live check that its plan names. A draft session that `bot-sessions test --draft` opened runs the `bot-sessions test` command that its message names. It drafts an issue for each failure in that command's output, as the [draft step](#draft-plan-build-review) describes, and files nothing when the tests pass. Tests run in the CI run on each push to `{baseBranch}`. A failed CI run on `{baseBranch}` becomes an issue through a [draft session](#draft-plan-build-review).
