// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"fmt"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	hiveDaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra/nexus"
)

var provisioningKeys = []string{
	"provisioning-nodes", "provisioning-shares", "provisioning-runs-as",
	"provisioning-max-cores", "provisioning-max-memory-gib", "provisioning-max-drive-gib",
}

// The limits are configuration and not in the database: no API call may
// widen what a delegated run can give an agent.
func addProvisioningFlags(flags *pflag.FlagSet) {
	flags.String("provisioning-nodes", "", "Comma-separated Nexus nodes that provisioned agents may use, each <url> or <url>=<node id>; the first is the default (empty: only --nexus-url)")
	flags.String("provisioning-shares", "", "Comma-separated host shares that a provisioned agent may ask for, besides the login of its team's default account")
	flags.String("provisioning-runs-as", "", "Comma-separated runs_as values that a provisioned agent may ask for (empty: none)")
	flags.Int("provisioning-max-cores", 8, "Most CPU cores of a provisioned agent's VM")
	flags.Int("provisioning-max-memory-gib", 32, "Most memory in GiB of a provisioned agent's VM")
	flags.Int("provisioning-max-drive-gib", 200, "Largest drive in GiB of a provisioned agent")
}

func provisioningLimits() (hiveDaemon.ProvisioningLimits, error) {
	l := hiveDaemon.ProvisioningLimits{
		Shares: splitList(viper.GetString("provisioning-shares")), RunsAs: splitList(viper.GetString("provisioning-runs-as")),
		MaxCores: viper.GetInt("provisioning-max-cores"), MaxMemoryGiB: viper.GetInt("provisioning-max-memory-gib"),
		MaxDriveGiB: viper.GetInt("provisioning-max-drive-gib"),
	}
	nodes := splitList(viper.GetString("provisioning-nodes"))
	if len(nodes) == 0 {
		nodes = splitList(viper.GetString("nexus-url"))
	}
	for i, n := range nodes {
		url, id, _ := strings.Cut(n, "=")
		url = strings.TrimRight(strings.TrimSpace(url), "/")
		if err := domain.ValidNodeURL(url); err != nil {
			return l, fmt.Errorf("--provisioning-nodes: entry %d: %w", i+1, err)
		}
		l.Nodes = append(l.Nodes, hiveDaemon.ProvisioningNode{URL: url, ID: strings.TrimSpace(id)})
	}
	return l, nil
}

// nexusDrives returns the keyed drive API of Nexus nodes, nil without
// --nexus-url.
func nexusDrives() (func(string) (hiveDaemon.NexusDrives, error), error) {
	client, err := newNexusClient()
	if client == nil || err != nil {
		return nil, err
	}
	return func(nodeURL string) (hiveDaemon.NexusDrives, error) {
		var node *nexus.Client
		node, err := client.ForNode(nodeURL)
		if err != nil {
			return nil, err
		}
		return node, nil
	}, nil
}
