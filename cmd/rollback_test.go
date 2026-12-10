package cmd

import (
	"testing"
)

func TestRollbackCommandFlags(t *testing.T) {
	// Verify the rollback command is properly registered on rootCmd
	found := false
	for _, cmd := range rootCmd.Commands() {
		if cmd.Use == "rollback <project-name>" {
			found = true

			// Check --latest flag exists
			f := cmd.Flags().Lookup("latest")
			if f == nil {
				t.Error("expected --latest flag to be defined")
			} else if f.DefValue != "false" {
				t.Errorf("expected --latest default false, got %s", f.DefValue)
			}

			// Check --backup-id flag exists
			f = cmd.Flags().Lookup("backup-id")
			if f == nil {
				t.Error("expected --backup-id flag to be defined")
			} else if f.DefValue != "" {
				t.Errorf("expected --backup-id default empty, got %s", f.DefValue)
			}

			// Check --no-snapshot flag exists
			f = cmd.Flags().Lookup("no-snapshot")
			if f == nil {
				t.Error("expected --no-snapshot flag to be defined")
			} else if f.DefValue != "false" {
				t.Errorf("expected --no-snapshot default false, got %s", f.DefValue)
			}

			break
		}
	}
	if !found {
		t.Error("rollback command not found on rootCmd")
	}
}

func TestRollbackRequiresExactlyOneArg(t *testing.T) {
	// The command has Args: cobra.ExactArgs(1), which means it should reject 0 or 2+ args.
	cmd := rollbackCmd

	// With no args
	err := cmd.Args(cmd, []string{})
	if err == nil {
		t.Error("expected error with 0 args")
	}

	// With one arg (should pass)
	err = cmd.Args(cmd, []string{"myproject"})
	if err != nil {
		t.Errorf("expected no error with 1 arg, got %v", err)
	}

	// With two args
	err = cmd.Args(cmd, []string{"myproject", "extra"})
	if err == nil {
		t.Error("expected error with 2 args")
	}
}
