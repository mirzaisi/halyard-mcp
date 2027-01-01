// Package stress holds edge-case and load tests for the parts of Halyard that
// exist on main. It contains tests only: it changes no product code and uses
// exported functions, the fake WhatsApp client and the pipe.
//
// Every test works in a fresh temporary data folder with a random master key
// and made-up numbers from +1 555 01xx; nothing touches a real install, the
// OS keychain or WhatsApp.
//
// A test that proves a bug is committed skipped through bug(t, reason), with
// a one-line reason that contains the word BUG, so the suite stays green and
// it can be switched on later (set HALYARD_STRESS_BUGS=1 to run them).
// docs/BUGS_FOUND.md lists them. The 13 bugs found first are fixed and
// their tests are on. Tests for bugs that show only by chance take a count
// for proof runs: HALYARD_STRESS_KILLS and HALYARD_STRESS_ROUNDS.
//
// The normal run stays under a minute. Set HALYARD_STRESS_LONG=1 for the full
// sizes (100,000 messages, one chat with 50,000, killed processes, 20 MCP
// processes); the measured numbers are written to the test log.
package stress
