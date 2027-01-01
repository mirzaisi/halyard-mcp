# Runs the receive-only guard. The real check is the type-aware Go test in
# internal/guard (it replaced the old per-line regex):
#   - only internal/waclient may touch the WhatsApp client, and only through
#     an allowlist of methods; aliases, method values, method expressions,
#     promoted methods and split calls are seen through the type checker;
#   - no reflect, no go:linkname, unsafe only where listed;
#   - no SQL that deletes, drops or rewrites archived rows;
#   - a bypass corpus (internal/guard/testdata/bypass) must all be caught;
#   - the daemon binary links no outward client method beyond a known list.
# The same test runs with `go test ./...` on every platform; this script is
# only a convenience for Windows.
$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot
$env:CGO_ENABLED = '0'
$env:GOARCH = 'amd64'
& go test ./internal/guard/ -count=1
if ($LASTEXITCODE -ne 0) {
  Write-Host "RECEIVE-ONLY GUARD FAILED (see the test output above)." -ForegroundColor Red
  exit 1
}
Write-Host "Receive-only guard passed."
exit 0
