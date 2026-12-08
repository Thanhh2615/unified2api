package protocol

import "testing"

func TestToolRenamesPrefixMatchingIncludesCaseInsensitiveOfficialAliases(t *testing.T) {
	renames := NewToolRenames()
	renames.Add("run_command", "mcp_run_command")
	renames.BindOfficial("shell", "run_command")

	if !renames.HasPrefix("sh") {
		t.Fatal("expected lowercase official prefix 'sh' to match")
	}
	if !renames.HasPrefix("She") {
		t.Fatal("expected mixed-case official prefix 'She' to match")
	}
	if !renames.HasLongerPrefix("She") {
		t.Fatal("expected mixed-case official prefix 'She' to hold for 'shell'")
	}
	if renames.HasLongerPrefix("shell") {
		t.Fatal("did not expect full match 'shell' to have longer prefix")
	}
	if renames.HasLongerPrefix("Shell") {
		t.Fatal("did not expect full case-variant match 'Shell' to have longer prefix")
	}
	if client, renamed := renames.Resolve("Shell"); !renamed || client != "run_command" {
		t.Fatalf("expected Resolve('Shell') -> ('run_command', true), got (%q, %v)", client, renamed)
	}
}
