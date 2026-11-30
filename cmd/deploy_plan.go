package cmd

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/fleetdeck/fleetdeck/internal/compose"
	"github.com/spf13/cobra"
)

func init() {
	var path, file string
	c := &cobra.Command{Use: "plan", Short: "Review effective Compose images, port publication and runtime policy without starting services", Args: cobra.NoArgs, PersistentPreRun: func(*cobra.Command, []string) {},
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := filepath.Abs(path)
			if err != nil {
				return err
			}
			raw, err := compose.Resolved(cmd.Context(), dir, file)
			if err != nil {
				return err
			}
			var model compose.Model
			if err := json.Unmarshal(raw, &model); err != nil || len(model.Services) == 0 {
				return fmt.Errorf("invalid Compose configuration")
			}
			type service struct {
				Name            string   `json:"name"`
				Image           string   `json:"image"`
				DigestPinned    bool     `json:"digest_pinned"`
				BuiltLocally    bool     `json:"built_locally"`
				EffectiveUser   string   `json:"compose_user"`
				ReadOnly        bool     `json:"read_only_root"`
				NoNewPrivileges bool     `json:"no_new_privileges"`
				Readiness       string   `json:"compose_healthcheck"`
				ProxyEnabled    string   `json:"traefik_enable_label,omitempty"`
				Ports           []string `json:"published_ports"`
			}
			services := []service{}
			for name, v := range model.Services {
				entry := service{Name: name, Image: v.Image, DigestPinned: strings.Contains(v.Image, "@sha256:") || strings.HasPrefix(v.Image, "sha256:"), BuiltLocally: v.Build != nil, EffectiveUser: v.User, ReadOnly: v.ReadOnly, NoNewPrivileges: slices.Contains(v.SecurityOpt, "no-new-privileges:true") || slices.Contains(v.SecurityOpt, "no-new-privileges") || slices.Contains(v.SecurityOpt, "no-new-privileges=true"), ProxyEnabled: v.Labels["traefik.enable"], Readiness: "image default or absent", Ports: []string{}}
				if entry.EffectiveUser == "" {
					entry.EffectiveUser = "image default"
				}
				if v.Healthcheck != nil {
					if v.Healthcheck.Disable || slices.Contains(v.Healthcheck.Test, "NONE") {
						entry.Readiness = "disabled"
					} else if len(v.Healthcheck.Test) > 0 {
						entry.Readiness = "configured"
					}
				}
				for _, port := range v.Ports {
					addr := port.HostIP
					if addr == "" {
						addr = "all interfaces"
					}
					host := port.Published
					if host == "" {
						host = "dynamic"
					}
					entry.Ports = append(entry.Ports, fmt.Sprintf("%s %s -> %d/%s", addr, host, port.Target, port.Protocol))
				}
				services = append(services, entry)
			}
			sort.Slice(services, func(i, j int) bool { return services[i].Name < services[j].Name })
			reason := "passed"
			decision := compose.ValidateRuntime(model, dir)
			if decision != nil {
				reason = decision.Error()
			}
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"project": model.Name, "allowed": decision == nil, "reason": reason, "services": services}); err != nil {
				return err
			}
			return decision
		}}
	c.Flags().StringVar(&path, "dir", ".", "Local Compose project directory")
	c.Flags().StringVar(&file, "file", "", "Compose file relative to the project directory")
	deployCmd.AddCommand(c)
}
