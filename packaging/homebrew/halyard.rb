# DRAFT Homebrew formula for Halyard's own tap (not homebrew/core).
#
# It builds from source with Go, so no unsigned download is quarantined
# by Gatekeeper. Switch to the cask in packaging/goreleaser.yaml once the
# macOS binaries are signed and notarized. See docs/PACKAGING.md.
class Halyard < Formula
  desc "MCP server for WhatsApp (not affiliated with WhatsApp or Meta)"
  homepage "https://example.invalid/halyard"
  url "https://example.invalid/halyard/archive/refs/tags/v0.1.0.tar.gz"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  license "GPL-3.0-only"

  depends_on "go" => :build

  def install
    ENV["CGO_ENABLED"] = "0"
    ldflags = "-s -w -X main.version=#{version}"
    system "go", "build", *std_go_args(ldflags:, output: bin/"halyard-daemon"), "./cmd/halyard-daemon"
    system "go", "build", *std_go_args(ldflags:, output: bin/"halyard-mcp"), "./cmd/halyard-mcp"
    # TODO: also build the app (./app/window, -tags production,purego). The
    # caveats below name `halyard uninstall`, which only the app provides.
  end

  # No `service do` block on purpose: Halyard writes its own per-user
  # LaunchAgent when the person turns on start at login, and removes it on
  # uninstall. Two launchd agents for one daemon would fight over the lock.

  def caveats
    <<~EOS
      Uninstalling with brew keeps your archive. Before `brew uninstall`,
      run `halyard uninstall` to remove Halyard from your AI apps and turn
      off start at login. Deleting the archive is a separate step in the app.
    EOS
  end

  test do
    assert_predicate bin/"halyard-daemon", :executable?
    assert_predicate bin/"halyard-mcp", :executable?
  end
end
