# Rules for coding agents

These short rules are for AI coding agents working in this repository. People: see [CONTRIBUTING.md](CONTRIBUTING.md),
which says the same at more length.

- Read docs/DESIGN.md first. If code and design disagree, say so; do not weaken the design silently.
- Never connect to WhatsApp, link a phone or send. Tests use the fake client and made-up data (numbers from +1 555 01xx).
- Never read a real Halyard archive or data folder. Point every run at a test folder.
- No real names, numbers, chats, employers or personal paths in code, tests, docs or commits.
- Build and test with the Go version in go.mod, GOTOOLCHAIN=local and CGO_ENABLED=0 (GOARCH=amd64 on Windows);
  `go vet ./...` and `go test ./...` must pass.
- Add Go modules only if DESIGN.md names them or the change explains why; pin versions and list them in
  THIRD_PARTY_NOTICES.md.
- Built files never go into the repository.
