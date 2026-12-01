package cmd

import "testing"

// Root and subcommand flags are package-level variables. pflag assigns each
// flag's default when NewRootCommand defines it, so every ExecuteArgs call
// starts from defaults. This test keeps that guarantee for callers that run
// several commands in one process (tests or embedding).
func TestExecuteArgsResetsFlagsBetweenCalls(t *testing.T) {
	dir := t.TempDir()
	if err := ExecuteArgs([]string{"--no-browser", "--client-id", "first", "--config-dir", dir, "version"}); err != nil {
		t.Fatal(err)
	}
	if !flagNoBrowser || flagClientID != "first" {
		t.Fatalf("first call flags: noBrowser=%v clientID=%q", flagNoBrowser, flagClientID)
	}
	if err := ExecuteArgs([]string{"--config-dir", dir, "version"}); err != nil {
		t.Fatal(err)
	}
	if flagNoBrowser || flagClientID != "" || flagGlobal || flagUpdateRemote {
		t.Fatalf("flags leaked between calls: noBrowser=%v clientID=%q global=%v updateRemote=%v",
			flagNoBrowser, flagClientID, flagGlobal, flagUpdateRemote)
	}
}
