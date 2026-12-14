## Tests

- New code gets a test.
- Put new tests next to similar ones.
- Keep tests minimal, with few comments.
- Assert on the value or the error itself instead of only success or failure. Add a control that succeeds.
- Prefer snapshots for text a person or model reads. Accept a changed snapshot only after reading the diff.
- After adding a check, break what it guards, watch it fail, then restore it.

### Running tests, builds and vet

The rules in this subsection cover builds and vet, such as `go build` and `go vet`, as well as tests.

- A change to docs or comments alone skips tests, builds and vet. A changed document only needs to render.
- While you iterate, run only the tests for the package or file that changed, such as `go test -run TestX ./internal/guard`. Skip the full suite.
- Run the full suite once, right before you ask the maintainer to push.
- A roborev fix that changes code runs the tests for its package.
- Run the full suite again only when code changed after that run, such as a roborev fix that lands after it. A commit or a roborev review that leaves code as it is skips it.
