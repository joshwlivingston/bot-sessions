## Tests

- New code gets a test.
- Put new tests next to similar ones.
- Keep tests minimal, with few comments.
- Assert on the value or the error itself instead of only success or failure. Add a control that succeeds.
- Prefer snapshots for text a person or model reads. Accept a changed snapshot only after reading the diff.

### Builds and tests

Sessions run no builds and no tests on the maintainer's machine, in any language. Tests run in the scheduled run on `{baseBranch}`. A failed scheduled run becomes an issue through a [draft session](#draft-plan-build-review).
