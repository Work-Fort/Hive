// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// newWakeCmds returns `hive agents wake` and `hive agents wake-spec`.
func newWakeCmds(opts *cliclient.Options, jsonOut *bool) []*cobra.Command {
	var req client.WakeRequest
	wakeCmd := &cobra.Command{
		Use:   "wake <id>",
		Short: "Start a persistent agent's VM, or recreate it from its wake spec",
		Long: "Starts the agent's stopped VM, or recreates the VM that Nexus reaped from the agent's wake spec\n" +
			"(see 'hive agents wake-spec'). Returns at once with a status: waking, already_running, disabled,\n" +
			"locked, not_wakeable, capacity_exceeded, drive_attached, nexus_unavailable, runtime_unavailable,\n" +
			"held or hold_unavailable. Exits non-zero unless\n" +
			"the agent is waking or running.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			res, err := c.WakeAgent(cmd.Context(), args[0], req)
			if res == nil {
				return err
			}
			out := cmd.OutOrStdout()
			if *jsonOut {
				if jerr := writeJSON(out, res); jerr != nil {
					return jerr
				}
				return err
			}
			fmt.Fprint(out, res.Status)
			if res.NexusVMID != "" {
				fmt.Fprintf(out, "\tnexus_vm_id=%s\trecreated=%t", res.NexusVMID, res.Recreated)
			}
			if res.RetryAfterSeconds > 0 {
				fmt.Fprintf(out, "\tretry_after_seconds=%d", res.RetryAfterSeconds)
			}
			fmt.Fprintln(out)
			return err
		},
	}
	wakeCmd.Flags().StringVar(&req.Reason, "reason", "", "Why the agent is woken (audit log)")
	wakeCmd.Flags().StringVar(&req.Channel, "channel", "", "Sharkfin channel of the message that woke it")
	wakeCmd.Flags().StringVar(&req.MessageID, "message-id", "", "ID of the message that woke it")
	wakeCmd.Flags().StringVar(&req.RequestedBy, "requested-by", "", "Who the wake is for")

	specCmd := &cobra.Command{
		Use:   "wake-spec",
		Short: "Show, set or delete how Hive recreates a persistent agent's VM",
	}
	printSpec := func(w io.Writer, s *client.AgentWakeSpec) error {
		if *jsonOut {
			return writeJSON(w, s)
		}
		ro := s.SecretsDriveReadOnly == nil || *s.SecretsDriveReadOnly
		fmt.Fprintf(w, "%s\tnode_id=%s\tvm_name=%s\tcores=%d\tmemory_gib=%d\tstate_drive=%s\tsecrets_drive=%s\tsecrets_read_only=%t\ttags=%s\tstopped_ttl_sec=%d",
			s.AgentID, s.NodeID, s.VMName, s.Cores, s.MemoryGiB, s.StateDrive, s.SecretsDrive, ro, strings.Join(s.Tags, ","), s.StoppedTTLSec)
		if len(s.Drives) > 0 {
			ds := make([]string, 0, len(s.Drives))
			for _, d := range s.Drives {
				if d.ReadOnly {
					ds = append(ds, d.ID+":ro")
				} else {
					ds = append(ds, d.ID)
				}
			}
			fmt.Fprintf(w, "\tdrives=%s", strings.Join(ds, ","))
		}
		if s.AllowRoot {
			fmt.Fprintf(w, "\tallow_root=true\tallow_root_reason=%q", s.AllowRootReason)
		}
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			fmt.Fprintf(w, "\tenv_keys=%s", strings.Join(keys, ","))
		}
		fmt.Fprintln(w)
		return nil
	}

	getCmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Show an agent's wake spec",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			s, err := c.GetAgentWakeSpec(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printSpec(cmd.OutOrStdout(), s)
		},
	}

	var (
		file            string
		spec            client.AgentWakeSpec
		envPairs        []string
		driveArgs       []string
		secretsWritable bool
	)
	setCmd := &cobra.Command{
		Use:   "set <id>",
		Short: "Set an agent's wake spec",
		Long: "Replaces the agent's wake spec. --file reads a JSON spec (- for stdin); flags override its fields.\n" +
			"Env values must not be secrets: secrets come from the drives. Needs agent:manage.",
		Example: "  hive agents wake-spec set dev --node-url https://node-1:8377 --node-id node-1 --cores 2 --memory 4 \\\n" +
			"    --state-drive dev-state --secrets-drive dev-secrets --env ADJUTANT_LOG_LEVEL=info",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var s client.AgentWakeSpec
			if file != "" {
				var data []byte
				var err error
				if file == "-" {
					data, err = io.ReadAll(cmd.InOrStdin())
				} else {
					data, err = os.ReadFile(file)
				}
				if err != nil {
					return fmt.Errorf("read %s: %w", file, err)
				}
				if json.Unmarshal(data, &s) != nil {
					return fmt.Errorf("%s is not a JSON wake spec", file)
				}
			}
			f := cmd.Flags()
			str := map[string]*string{
				"node-url": &s.NodeURL, "node-id": &s.NodeID, "vm-name": &s.VMName, "state-drive": &s.StateDrive,
				"secrets-drive": &s.SecretsDrive, "network": &s.NetworkID, "root-size": &s.RootSize, "runs-as": &s.RunsAs,
				"restart-policy": &s.RestartPolicy,
			}
			from := map[string]*string{
				"node-url": &spec.NodeURL, "node-id": &spec.NodeID, "vm-name": &spec.VMName, "state-drive": &spec.StateDrive,
				"secrets-drive": &spec.SecretsDrive, "network": &spec.NetworkID, "root-size": &spec.RootSize, "runs-as": &spec.RunsAs,
				"restart-policy": &spec.RestartPolicy,
			}
			for name, dst := range str {
				if f.Changed(name) {
					*dst = *from[name]
				}
			}
			ints := map[string][2]*int{
				"cores": {&s.Cores, &spec.Cores}, "memory": {&s.MemoryGiB, &spec.MemoryGiB},
				"max-idle-minutes": {&s.MaxIdleMinutes, &spec.MaxIdleMinutes}, "max-duration-minutes": {&s.MaxDurationMinutes, &spec.MaxDurationMinutes},
				"stopped-ttl-sec": {&s.StoppedTTLSec, &spec.StoppedTTLSec},
			}
			for name, p := range ints {
				if f.Changed(name) {
					*p[0] = *p[1]
				}
			}
			if f.Changed("share") {
				s.Shares = spec.Shares
			}
			if f.Changed("drive") {
				drives, err := parseWakeDrives(driveArgs)
				if err != nil {
					return err
				}
				s.Drives = drives
			}
			if f.Changed("tag") {
				s.Tags = spec.Tags
			}
			if f.Changed("allow-root") {
				s.AllowRoot = spec.AllowRoot
				if !s.AllowRoot && !f.Changed("allow-root-reason") {
					s.AllowRootReason = ""
				}
			}
			if f.Changed("allow-root-reason") {
				s.AllowRootReason = spec.AllowRootReason
			}
			if f.Changed("secrets-drive-writable") {
				ro := !secretsWritable
				s.SecretsDriveReadOnly = &ro
			}
			if f.Changed("env") {
				s.Env = map[string]string{}
				for _, kv := range envPairs {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || k == "" {
						// Never echo the argument: it may hold a value.
						return errors.New("--env takes KEY=VALUE")
					}
					s.Env[k] = v
				}
			}
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			got, err := c.PutAgentWakeSpec(cmd.Context(), args[0], s)
			if err != nil {
				return err
			}
			return printSpec(cmd.OutOrStdout(), got)
		},
	}
	fl := setCmd.Flags()
	fl.StringVar(&file, "file", "", "JSON wake spec to start from (- reads stdin)")
	fl.StringVar(&spec.NodeURL, "node-url", "", "Nexus node with the agent's drives; Hive calls it directly (required only by the nexus wake backend)")
	fl.StringVar(&spec.NodeID, "node-id", "", "Cluster ID of that node")
	fl.StringVar(&spec.VMName, "vm-name", "", "Name of the recreated VM (default the agent ID)")
	fl.StringVar(&spec.StateDrive, "state-drive", "", "Drive attached writable")
	fl.StringVar(&spec.SecretsDrive, "secrets-drive", "", "Drive with the agent's secrets (read-only by default)")
	fl.BoolVar(&secretsWritable, "secrets-drive-writable", false, "Attach the secrets drive writable")
	fl.StringArrayVar(&driveArgs, "drive", nil, "Further drive to attach after the state and secrets drives, as <id> or <id>:ro (repeatable, in attach order; writable unless :ro)")
	fl.StringSliceVar(&spec.Shares, "share", nil, "Allowlisted read-only host share (repeatable)")
	fl.StringVar(&spec.NetworkID, "network", "", "Virtual network ID or name")
	fl.IntVar(&spec.Cores, "cores", 0, "CPU cores; applied at the next wake or replacement")
	fl.IntVar(&spec.MemoryGiB, "memory", 0, "Memory in GiB; applied at the next wake or replacement")
	fl.StringVar(&spec.RootSize, "root-size", "", "Root filesystem size, e.g. 10G")
	fl.StringSliceVar(&spec.Tags, "tag", nil, "VM tag (repeatable; must include agent; default agent)")
	fl.StringVar(&spec.RunsAs, "runs-as", "", "Identity that runs inside the VM")
	fl.StringArrayVar(&envPairs, "env", nil, "Non-secret VM environment variable KEY=VALUE (repeatable)")
	fl.StringVar(&spec.RestartPolicy, "restart-policy", "", "none, on-boot or always")
	fl.IntVar(&spec.MaxIdleMinutes, "max-idle-minutes", 0, "Nexus reaps the VM after this long idle")
	fl.IntVar(&spec.MaxDurationMinutes, "max-duration-minutes", 0, "Nexus reaps the VM after this long")
	fl.IntVar(&spec.StoppedTTLSec, "stopped-ttl-sec", 0, "Nexus deletes the VM this long after it stopped (default 600)")
	fl.BoolVar(&spec.AllowRoot, "allow-root", false, "Let Nexus run the VM from a root (USER 0) image (needs --allow-root-reason)")
	fl.StringVar(&spec.AllowRootReason, "allow-root-reason", "", "Why the VM may run as root; one line, sent to Nexus")

	deleteCmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete an agent's wake spec",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := newClient(cmd, opts)
			if err != nil {
				return err
			}
			if err := c.DeleteAgentWakeSpec(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted wake spec of %s\n", args[0])
			return nil
		},
	}
	specCmd.AddCommand(getCmd, setCmd, deleteCmd)
	return []*cobra.Command{wakeCmd, specCmd}
}

// parseWakeDrives parses --drive values: <id> (writable), <id>:ro or <id>:rw.
// Drive IDs may hold ':', so only a trailing :ro or :rw is a mode. Hive
// validates the IDs.
func parseWakeDrives(args []string) ([]client.WakeDrive, error) {
	out := make([]client.WakeDrive, 0, len(args))
	for _, a := range args {
		a = strings.TrimSpace(a)
		d := client.WakeDrive{ID: a}
		if id, ok := strings.CutSuffix(a, ":ro"); ok {
			d = client.WakeDrive{ID: id, ReadOnly: true}
		} else if id, ok := strings.CutSuffix(a, ":rw"); ok {
			d.ID = id
		}
		if d.ID == "" {
			return nil, errors.New("--drive takes <id>, <id>:ro or <id>:rw")
		}
		out = append(out, d)
	}
	return out, nil
}
