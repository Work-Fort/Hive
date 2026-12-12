// SPDX-License-Identifier: GPL-3.0-or-later
package skills

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

//go:embed embedded/*/SKILL.md
var embeddedFS embed.FS

// SkillSummary describes an embedded skill extracted from its SKILL.md frontmatter.
type SkillSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	raw         string
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// NewCmd returns the `hive skills` cobra command tree.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "List and display embedded Hive usage skills",
		Long: "Embedded skills document Hive CLI workflows and credential conventions.\n" +
			"Read them once at the start of an interactive or container agent session.",
		Example: "  hive skills list\n  hive skills show hive-agent-quickstart",
	}

	var jsonOut bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List available embedded skills",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			skills, err := loadSkills()
			if err != nil {
				return err
			}
			if jsonOut {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(skills)
			}
			for _, s := range skills {
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", s.Name, s.Description)
			}
			return nil
		},
	}
	listCmd.Flags().BoolVar(&jsonOut, "json", false, "Emit JSON output")

	showCmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Print a skill's full Markdown instructions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			skills, err := loadSkills()
			if err != nil {
				return err
			}
			want := strings.TrimSpace(args[0])
			var names []string
			for _, s := range skills {
				names = append(names, s.Name)
				if s.Name == want {
					_, err := fmt.Fprint(cmd.OutOrStdout(), s.raw)
					return err
				}
			}
			return fmt.Errorf("unknown skill %q (available: %s)", want, strings.Join(names, ", "))
		},
	}

	cmd.AddCommand(listCmd, showCmd)
	return cmd
}

func loadSkills() ([]SkillSummary, error) {
	matches, err := fs.Glob(embeddedFS, "embedded/*/SKILL.md")
	if err != nil {
		return nil, fmt.Errorf("glob embedded skills: %w", err)
	}
	skills := make([]SkillSummary, 0, len(matches))
	for _, p := range matches {
		data, err := embeddedFS.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read embedded skill %s: %w", p, err)
		}
		raw := string(data)
		fm, err := parseFrontmatter(raw)
		if err != nil {
			return nil, fmt.Errorf("parse frontmatter in %s: %w", p, err)
		}
		name := strings.TrimSpace(fm.Name)
		if name == "" {
			name = filepath.Base(filepath.Dir(p))
		}
		skills = append(skills, SkillSummary{
			Name:        name,
			Description: strings.TrimSpace(fm.Description),
			raw:         raw,
		})
	}
	sort.Slice(skills, func(i, j int) bool {
		return skills[i].Name < skills[j].Name
	})
	return skills, nil
}

func parseFrontmatter(content string) (skillFrontmatter, error) {
	const delim = "---"
	trimmed := strings.TrimPrefix(content, "\ufeff")
	if !strings.HasPrefix(trimmed, delim) {
		return skillFrontmatter{}, errors.New("missing opening YAML frontmatter delimiter")
	}
	rest := strings.TrimPrefix(trimmed, delim)
	rest = strings.TrimLeft(rest, "\r\n")
	idx := strings.Index(rest, "\n"+delim)
	if idx < 0 {
		idx = strings.Index(rest, "\r\n"+delim)
	}
	if idx < 0 {
		return skillFrontmatter{}, errors.New("missing closing YAML frontmatter delimiter")
	}
	yamlBlock := rest[:idx]
	var fm skillFrontmatter
	if err := yaml.Unmarshal([]byte(yamlBlock), &fm); err != nil {
		return skillFrontmatter{}, err
	}
	return fm, nil
}
