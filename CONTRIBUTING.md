# Contributing to Halyard

Thank you for helping. Halyard handles other people's messages, so a few rules matter more here than in most projects.

## Before you start

- Read [docs/DESIGN.md](docs/DESIGN.md). Every change must keep its two rules: only allowed chats can be read
  through the tool, and nothing the person did not approve is done. A change that weakens either is not merged, also
  behind a flag, a setting or a debug build.
- For a bigger change, open an issue first ("Idea or request") so we can agree on the approach.
- A security problem is never an issue or a pull request: follow [SECURITY.md](SECURITY.md).

## Data: made-up only

- Never connect a real WhatsApp account, link a phone or send a message from tests or examples. Tests use the fake
  client (`internal/waclient/fake`), the seed data (`test/seed`) and temporary folders.
- Phone numbers in code, tests and docs are made up, from `+1 555 0100` to `+1 555 0199`. Names are made up too
  (`Alice`, `Bob`, `Example`).
- No real messages, names, numbers, employers or personal paths in code, tests, docs, commits, issues or screenshots.
  Paths use `C:\Users\you\...` or `C:\Users\Example\...`.
- Never read a real Halyard archive. Point every run at a test folder (`HALYARD_HOME`, or the tests' temporary
  folders).

## macOS and Linux

Halyard is meant to work on Windows, macOS and Linux, but has been tried on Windows only. Reports and fixes from the
other two help most: does the window open, does the keychain or keyring work, does it start at sign-in, does your AI
app find it? Install steps: [docs/INSTALL.md](docs/INSTALL.md). Say the system and version, and use made-up chats
(`go run ./cmd/halyard-trial`).

## Build and test

Use the Go version named in `go.mod` (`toolchain go1.27.5`) with downloads off. On Windows:

```
set GOTOOLCHAIN=local& set CGO_ENABLED=0& set GOARCH=amd64
go vet ./...
go test ./...
```

On macOS and Linux the same with `export`. Builds are pure Go (`CGO_ENABLED=0`); the window needs `-tags production`,
plus `purego` on macOS and Linux (see [docs/APP_SHELL.md](docs/APP_SHELL.md)).

Longer, opt-in runs:

- Install test, with the real programs in temporary folders: `HALYARD_INSTALL_TEST=1 go test -p 2 ./packaging/installtest/`
  ([docs/PACKAGING.md](docs/PACKAGING.md)).
- Stress tests: `HALYARD_STRESS_LONG=1 go test ./internal/stress/` ([docs/BUGS_FOUND.md](docs/BUGS_FOUND.md)).
- Try the window on made-up data: `go run ./cmd/halyard-trial`.
- The Windows release zip: `go run ./packaging/release -version <version> -out <folder outside the repository>`.

## What a change needs

- Tests for what it changes, with the fake client. A fix comes with a test that failed before it.
- `go vet ./...` and `go test ./...` passing. The guard in `internal/guard` fails the build on cgo, assembly, `.syso`
  files and on any package other than `internal/waclient` reaching the WhatsApp library; do not work around it.
- New Go modules only with a reason in the pull request, pinned in `go.mod`, and listed in
  [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). No telemetry, no network port, no new network request.
- Texts a person sees go into `locales/` under a key; English is the source ([docs/LANGUAGES.md](docs/LANGUAGES.md)).
- If the README or a doc makes a new claim, add its proof to [docs/CLAIMS.md](docs/CLAIMS.md).
- Small commits that say why, not only what.

## Licence

Halyard is [GPL-3.0](LICENSE). By contributing you agree that your contribution is licensed under the same terms.
