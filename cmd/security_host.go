package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/config"
	"github.com/fleetdeck/fleetdeck/internal/deliverystate"
	"github.com/fleetdeck/fleetdeck/internal/deploy"
	"github.com/fleetdeck/fleetdeck/internal/hostguard"
	"github.com/fleetdeck/fleetdeck/internal/monitor"
	"github.com/fleetdeck/fleetdeck/internal/securitywatch"
	"github.com/spf13/cobra"
	"regexp"
)

func init() {
	var paths []string
	var docker, notify, failFindings bool
	var baseline, state, label, language string
	propose := &cobra.Command{Use: "host-baseline", Short: "Print private candidate evidence for independent review, without approving it", Args: cobra.NoArgs, PersistentPreRun: func(*cobra.Command, []string) {}, RunE: func(cmd *cobra.Command, args []string) error {
		if runtime.GOOS != "linux" || len(paths) == 0 {
			return fmt.Errorf("run on Linux and specify reviewed --watch paths")
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 45*time.Second)
		defer cancel()
		report := hostguard.Inspect(ctx, securitywatch.ExecRunner{}, hostguard.Baseline{Watch: paths, Docker: docker})
		if len(report.Unknown) != 0 {
			return fmt.Errorf("cannot propose incomplete baseline: %v", report.Unknown)
		}
		data, err := json.MarshalIndent(report.Current, "", "  ")
		if err != nil {
			return err
		}
		if _, err = hostguard.Parse(data); err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), string(data))
		return err
	}}
	propose.Flags().StringArrayVar(&paths, "watch", nil, "Absolute access policy file or small configuration directory (repeatable)")
	propose.Flags().BoolVar(&docker, "docker", true, "Include Docker-published ports")
	check := &cobra.Command{Use: "host-check", Short: "Compare listeners, access files and SSH bans against a private approved baseline", Args: cobra.NoArgs, PersistentPreRun: func(*cobra.Command, []string) {}, RunE: func(cmd *cobra.Command, args []string) error {
		if runtime.GOOS != "linux" || !filepath.IsAbs(baseline) || !filepath.IsAbs(state) || filepath.Dir(filepath.Clean(baseline)) == filepath.Clean(state) || filepath.Clean(state) != state || filepath.Clean(baseline) != baseline || (language != "de" && language != "en") {
			return fmt.Errorf("requires Linux, separate absolute baseline and state paths, and de or en")
		}
		if err := os.MkdirAll(state, 0700); err != nil {
			return err
		}
		latest := filepath.Join(state, "latest.json")
		if err := deliverystate.PrivateDir(latest); err != nil {
			return err
		}
		// Reject directory aliases before creating any lock or evidence files.
		real, err := filepath.EvalSymlinks(state)
		if err != nil || real != state || !deliverystate.OwnedDir(state) {
			return fmt.Errorf("use a private state directory owned by this account without symlinks")
		}
		lock, err := deploy.AcquireLock(state)
		if err != nil {
			return err
		}
		defer lock.Release()
		ctx, cancel := context.WithTimeout(cmd.Context(), 45*time.Second)
		defer cancel()
		v := hostguard.Report{Banned: -1, Unknown: []string{"baseline"}}
		real, e := filepath.EvalSymlinks(baseline)
		if e == nil && real == baseline && deliverystate.OwnedDir(filepath.Dir(baseline)) {
			data, err := deliverystate.ReadOwned(baseline, 2<<20)
			if err == nil {
				if b, e := hostguard.Parse(data); e == nil {
					v = hostguard.Inspect(ctx, securitywatch.ExecRunner{}, b)
				}
			}
		}
		now := time.Now().UTC()
		digest, a := v.Alert(label, language, now)
		private := struct {
			Checked time.Time        `json:"checked_at"`
			Report  hostguard.Report `json:"report"`
		}{now, v}
		if err = deliverystate.Write(latest, private, 4<<20); err != nil {
			return err
		}
		if err = hostguard.Remember(filepath.Join(state, "history.json"), now, digest, v); err != nil {
			return err
		}
		if notify {
			if !regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._ -]{0,79}$").MatchString(label) {
				return fmt.Errorf("choose a short non-secret --server-label")
			}
			cfg, err = config.Load(cfgFile)
			if err != nil {
				return fmt.Errorf("cannot load private notification configuration")
			}
			providers, err := alertProviders(cmd)
			if err != nil {
				return err
			}
			q, err := monitor.NewDurableAlertManager(providers, 1, filepath.Join(state, "deliveries.json"))
			if err != nil {
				return err
			}
			defer q.Close()
			// Allow a full queue to make progress before accepting more events.
			if err = q.RetryPending(now); err != nil {
				return err
			}
			if err = q.Observe("host", digest, a); err != nil {
				return err
			}
			if err = q.RetryPending(time.Now().UTC()); err != nil {
				return err
			}
			if n := q.PendingCount(); n > 0 {
				return fmt.Errorf("%d host notification(s) still queued, check delivery and retain the state directory", n)
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "new=%d missing=%d changed=%d unknown=%d banned=%d\n", len(v.Opened), len(v.Closed), len(v.Changed), len(v.Unknown), v.Banned)
		if len(v.Unknown) > 0 {
			return fmt.Errorf("host check incomplete, inspect private latest.json")
		}
		if failFindings && digest != "" {
			return fmt.Errorf("host review required, inspect private latest.json")
		}
		return nil
	}}
	check.Flags().BoolVar(&failFindings, "fail-on-findings", false, "Also exit nonzero on complete observations that need review")
	check.Flags().StringVar(&baseline, "baseline", "", "Approved private baseline file")
	check.Flags().StringVar(&state, "state-dir", "", "Separate private directory for reports and delivery state")
	check.Flags().StringVar(&label, "server-label", "", "Public-safe notification label")
	check.Flags().StringVar(&language, "language", "en", "Notification language (de or en)")
	check.Flags().BoolVar(&notify, "notify", false, "Deliver changed findings through enrolled channels")
	check.Flags().String("telegram-config", "", "Private Telegram configuration")
	check.Flags().String("smtp-config", "", "Private SMTP configuration")
	securityCmd.AddCommand(propose, check)
}
