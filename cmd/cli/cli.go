// SPDX-License-Identifier: Apache-2.0
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
)

// Commands returns all Bash-first CLI top-level commands for Hive.
func Commands() []*cobra.Command {
	return []*cobra.Command{
		newGetProvisioningCmd(),
		newHealthCmd(),
		newTeamsCmd(),
		newDirectoryCmd(),
		newPrefsCmd(),
		newDevicesCmd(),
		newRolesCmd(),
		newBasePromptsCmd(),
		newCatalogCmd(),
		newProfileCmd(),
		newDocsCmd(),
		newMemoryCmd(),
		newHistoryCmd(),
		newHandoffCmd(),
		newTasksCmd(),
		newAgentsCmd(),
		newToolSetsCmd(),
		newRuntimeImagesCmd(),
		newRuntimeEnvCmd(),
		newSettingsCmd(),
		newProjectsCmd(),
		newPoolCmd(),
		newRolloutCmd(),
		newFleetCmd(),
	}
}

func bindClientFlags(cmd *cobra.Command, opts *cliclient.Options, jsonOut *bool) {
	cliclient.RegisterPersistentFlags(cmd, opts)
	cmd.PersistentFlags().BoolVar(jsonOut, "json", false, "Emit JSON output")
}

func newClient(cmd *cobra.Command, opts *cliclient.Options) (*client.Client, error) {
	opts.Resolve(cmd)
	return opts.RESTClient()
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func readTextInput(inline, filePath string, inlineChanged, fileChanged bool, stdin io.Reader) (string, bool, error) {
	if inlineChanged && fileChanged {
		return "", false, errors.New("specify either inline value or file input, not both")
	}
	if fileChanged {
		if strings.TrimSpace(filePath) == "" {
			return "", false, errors.New("input file path must not be empty")
		}
		var data []byte
		var err error
		if filePath == "-" {
			data, err = io.ReadAll(stdin)
		} else {
			data, err = os.ReadFile(filePath)
		}
		if err != nil {
			return "", false, fmt.Errorf("read input %q: %w", filePath, err)
		}
		return string(data), true, nil
	}
	if inlineChanged {
		return inline, true, nil
	}
	return "", false, nil
}

func resolveSelfAgent(ctx context.Context, c *client.Client) (*client.Agent, error) {
	me, err := c.GetMe(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve caller agent identity: %w", err)
	}
	return me, nil
}
