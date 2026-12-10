package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/fleetdeck/fleetdeck/internal/bootstrap"
	"github.com/spf13/cobra"
)

func init() {
	var user, key, fp, dir string
	plan := &cobra.Command{Use: "operator-plan", Short: "Prepare private files for a separate MFA operator without changing access", Args: cobra.NoArgs, PersistentPreRun: func(*cobra.Command, []string) {}, RunE: func(cmd *cobra.Command, args []string) error {
		rules, err := bootstrap.OperatorPlan(user)
		if err != nil {
			return err
		}
		st, err := os.Lstat(key)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
			return fmt.Errorf("provide one small public key file")
		}
		data, err := os.ReadFile(key)
		if err != nil {
			return err
		}
		public, err := bootstrap.OperatorKey(data, fp)
		if err != nil {
			return err
		}
		if err = os.Mkdir(dir, 0700); err != nil {
			return fmt.Errorf("create a new private output directory: %w", err)
		}
		for name, body := range map[string]string{user + ".pub": public, "sshd.review": rules, "sudoers.review": user + " ALL=(ALL:ALL) PASSWD: ALL\n"} {
			if err = os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
				return err
			}
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Prepared review files only. No account or privilege changed. Verify PAM, emergency access and a fresh MFA login before sudo. See docs/PERSONAL_OPERATORS.md.")
		return nil
	}}
	plan.Flags().StringVar(&user, "user", "", "New personal account")
	plan.Flags().StringVar(&key, "public-key", "", "Ed25519 public file from the operator")
	plan.Flags().StringVar(&fp, "fingerprint", "", "Independently confirmed OpenSSH SHA256 fingerprint")
	plan.Flags().StringVar(&dir, "output", "", "New private directory, never overwritten")
	check := &cobra.Command{Use: "operator-check", Short: "Check effective sshd -T -C output from standard input", Args: cobra.NoArgs, PersistentPreRun: func(*cobra.Command, []string) {}, RunE: func(cmd *cobra.Command, args []string) error {
		user, _ := cmd.Flags().GetString("user")
		data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), (1<<20)+1))
		if err != nil || len(data) > 1<<20 {
			return fmt.Errorf("invalid SSH configuration input")
		}
		if err := bootstrap.CheckOperator(user, string(data)); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "SSH directives match for the supplied case. PAM enrollment, other source addresses, file ownership, sudo and real login remain separate checks.")
		return nil
	}}
	check.Flags().String("user", "", "Personal account used with sshd -T -C")
	serverCmd.AddCommand(plan, check)
}
