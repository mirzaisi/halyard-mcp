# Vulnerability scan

## Current state

- **Last scan:** 26 Dec 2026, govulncheck v1.11.0 with Go 1.27.5 (database of 16 Dec 2026): **no vulnerabilities
  found**. Source mode for the whole code on Windows, Linux and macOS (the window with the build tags it is built with); binary
  mode for the three Windows programs.
- **Earlier finding, fixed:** GO-2026-7051, excessive CPU use in IDNA processing (`golang.org/x/net/idna`), found on
  24 Dec 2026 in `golang.org/x/net` v0.63.0 (indirect) and reported as reachable. Raised to v0.64.0; the scan above no
  longer reports it.
- **Toolchain:** `go.mod` says `go 1.27.1` and `toolchain go1.27.5`. With `GOTOOLCHAIN=auto` a Go older than 1.27.5
  switches to (downloads) 1.27.5. With `GOTOOLCHAIN=local`, which this project uses so that nothing is downloaded, the
  toolchain line is only advice: an older local Go 1.27.x would still build. Build only with Go 1.27.5 and check
  `go version -m` of each program before publishing.

## How to run it

Once per program and system, with the project's Go first on `PATH`, `GOTOOLCHAIN=local`, `GOARCH=amd64`,
`CGO_ENABLED=0`, from the repository root:

```
govulncheck ./...                                   # source scan, Windows
GOOS=linux  govulncheck -tags production,purego ./...   # source scan, Linux
GOOS=darwin govulncheck -tags production,purego ./...   # source scan, macOS
go build -o halyard-daemon.exe ./cmd/halyard-daemon && govulncheck -mode=binary halyard-daemon.exe
go build -o halyard-mcp.exe    ./cmd/halyard-mcp    && govulncheck -mode=binary halyard-mcp.exe
go build -tags production -o halyard.exe ./app/window && govulncheck -mode=binary halyard.exe
```

The binary scans can also be run on the three programs in the release zip (`packaging/release`). govulncheck contacts
vuln.go.dev. Run it right before publishing; a reachable finding blocks a release.

## Results

| Run | Date | Go | Target | Result |
|---|---|---|---|---|
| source scan | 24 Dec 2026 | 1.27.5 | source, Windows, Linux, macOS | 1 reachable finding: GO-2026-7051 in `golang.org/x/net` v0.63.0 (exit 3). Fixed since by v0.64.0; binary mode not run |
| before publishing | 26 Dec 2026 | 1.27.5 | source: Windows, Linux and macOS (all); binary: `halyard-daemon`, `halyard-mcp`, `halyard` for Windows | no vulnerabilities found (exit 0) |
