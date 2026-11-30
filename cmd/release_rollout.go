package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/fleetdeck/fleetdeck/internal/releasejob"
	"github.com/spf13/cobra"
)

// The local plan and SSH aliases are operator-owned. A remote receiver accepts
// only a job for its preconfigured staging target and pinned image repositories.
type rolloutNode struct {
	Host     string `json:"host"`
	Manifest string `json:"manifest"`
	Probe    string `json:"probe"`
	request  releasejob.Request
}
type rolloutPlan struct {
	ObservationSeconds int           `json:"observation_seconds"`
	Nodes              []rolloutNode `json:"nodes"`
}

var sshAlias = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)

func rolloutImages(request releasejob.Request) map[string]string {
	refs := map[string]string{}
	for _, image := range request.Images {
		refs[image.Component] = image.Reference
	}
	return refs
}
func readRollout(path string) (rolloutPlan, error) {
	var p rolloutPlan
	file, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return p, err
	}
	if len(raw) > 1<<20 {
		return p, errors.New("rollout plan exceeds 1 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || p.ObservationSeconds < 10 || p.ObservationSeconds > 3600 || len(p.Nodes) < 1 || len(p.Nodes) > 32 {
		return p, errors.New("invalid rollout plan or observation window")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return p, err
	}
	defer root.Close()
	hosts := map[string]bool{}
	jobs := map[string]bool{}
	for i := range p.Nodes {
		n := &p.Nodes[i]
		u, err := url.Parse(n.Probe)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || !sshAlias.MatchString(n.Host) || !filepath.IsLocal(n.Manifest) || hosts[n.Host] {
			return p, errors.New("invalid or duplicate rollout destination")
		}
		hosts[n.Host] = true
		f, err := root.Open(n.Manifest)
		if err != nil {
			return p, err
		}
		n.request, err = releasejob.Decode(f)
		f.Close()
		if err != nil {
			return p, err
		}
		if n.request.Target.Environment != "staging" || jobs[n.request.JobID] {
			return p, errors.New("rollout requires one distinct staging job per SSH receiver")
		}
		jobs[n.request.JobID] = true
		first := p.Nodes[0].request
		if n.request.ReleaseID != first.ReleaseID || n.request.ManifestDigest != first.ManifestDigest || !maps.Equal(rolloutImages(n.request), rolloutImages(first)) {
			return p, errors.New("all nodes must select the same immutable release and component images")
		}
	}
	return p, nil
}

func receiverCall(ctx context.Context, host, action string, body []byte, output any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-x", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=10", "--", host, action)
	cmd.Stdin = bytes.NewReader(body)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	const limit = 128 << 10
	data, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
	if readErr != nil || len(data) > limit {
		cancel()
	}
	err = cmd.Wait()
	if err != nil || readErr != nil || len(data) > limit || json.Unmarshal(data, output) != nil {
		return fmt.Errorf("receiver %s did not confirm %s", host, action)
	}
	return nil
}

func applyRolloutNode(ctx context.Context, n rolloutNode) error {
	data, err := json.Marshal(n.request)
	if err != nil {
		return err
	}
	var result releasejob.Result
	if err := receiverCall(ctx, n.Host, "apply", data, &result); err != nil {
		return err
	}
	r := n.request
	if result.SchemaVersion != r.SchemaVersion || result.Status != "succeeded" || result.JobID != r.JobID || result.IdempotencyKey != r.IdempotencyKey || result.ReleaseID != r.ReleaseID || result.TargetID != r.Target.ID || result.Health == nil || result.Health.ChecksPassed < 1 {
		return fmt.Errorf("receiver %s returned incomplete release evidence", n.Host)
	}
	return nil
}

func checkRolloutNode(ctx context.Context, n rolloutNode) error {
	var state struct {
		Target  string
		Current string `json:"current_release_id"`
	}
	if err := receiverCall(ctx, n.Host, "status", nil, &state); err != nil {
		return err
	}
	if state.Target != n.request.Target.ID || state.Current != n.request.ReleaseID {
		return fmt.Errorf("current release differs on %s", n.Host)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.Probe, nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("independent health probe for %s failed", n.Host)
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("independent health probe for %s returned %d", n.Host, response.StatusCode)
	}
	return nil
}

func (p rolloutPlan) run(ctx context.Context, apply, check func(context.Context, rolloutNode) error, wait func(context.Context, time.Duration) error, progress io.Writer) error {
	for i, n := range p.Nodes {
		if err := apply(ctx, n); err != nil {
			return err
		}
		for sample := 0; sample < 3; sample++ {
			if sample > 0 {
				if err := wait(ctx, time.Duration(p.ObservationSeconds)*time.Second/2); err != nil {
					return err
				}
			}
			for _, active := range p.Nodes[:i+1] {
				if err := check(ctx, active); err != nil {
					return err
				}
			}
		}
		fmt.Fprintf(progress, "%s: release %s verified through the observation window\n", n.Host, n.request.ReleaseID)
	}
	return nil
}

func init() {
	var apply bool
	c := &cobra.Command{Use: "rollout <plan.json>", Short: "Validate or apply a canary-first sequence on bounded staging receivers", Args: cobra.ExactArgs(1), PersistentPreRun: func(*cobra.Command, []string) {},
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := readRollout(args[0])
			if err != nil {
				return err
			}
			if !apply {
				fmt.Fprintf(cmd.OutOrStdout(), "Valid staging rollout: %d receivers, release %s, %ds observation per stage\n", len(p.Nodes), p.Nodes[0].request.ReleaseID, p.ObservationSeconds)
				return nil
			}
			wait := func(ctx context.Context, d time.Duration) error {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-timer.C:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return p.run(cmd.Context(), applyRolloutNode, checkRolloutNode, wait, cmd.OutOrStdout())
		}}
	c.Flags().BoolVar(&apply, "apply", false, "Apply the validated sequence using operator-configured SSH aliases")
	releaseCmd.AddCommand(c)
}
