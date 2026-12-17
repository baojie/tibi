# Contributing

Bug reports and pull requests are welcome. For a larger change, open an issue
first so we can agree on the approach. Report security problems privately, as
described in [docs/SECURITY.md](docs/SECURITY.md).

## Before you send a change

```sh
gofmt -l .                    # prints nothing
go vet ./...
go test -race ./...
scripts/test-s3.sh ./...      # if you touched storage (needs Docker)
scripts/e2e/run.sh            # if you touched the web pages or the extension
```

- The API is described in `api/openapi.yaml`, and the tests check every
  response against it. After editing it, regenerate what is derived from it:
  `go run ./tools/apidoc > docs/API.md` and
  `go run ./tools/apidoc -js > extensions/chrome/lib/api.gen.js`.
- `README.md` and `README.zh.md` say the same thing in two languages: when you
  change one, change the other in the same commit. Commands and settings must
  be identical; the prose need not be a literal translation.
- Note changes users will notice in `CHANGELOG.md`.
- Use made-up data in tests and examples (`example.com`, `alice`, `bob`),
  never real names, addresses or tokens.

By contributing you agree that your work is licensed under the
[AGPL-3.0-only](LICENSE).
