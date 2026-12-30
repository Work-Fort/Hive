// SPDX-License-Identifier: Apache-2.0
package transfer

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Work-Fort/Hive/internal/domain"
)

// YAML types matching the spec file formats.

type TeamFile struct {
	Name           string `yaml:"name"`
	Slug           string `yaml:"slug,omitempty"`
	DisplayName    string `yaml:"display_name,omitempty"`
	SharkfinHandle string `yaml:"sharkfin_handle,omitempty"`
	// RolesLocked is nil in files of older exports: the setting stays as it is.
	RolesLocked *bool `yaml:"roles_locked,omitempty"`
	// OrgMemory is empty in files of older exports: an existing team keeps its
	// setting, and a new one gets full.
	OrgMemory string    `yaml:"org_memory,omitempty"`
	CreatedAt time.Time `yaml:"created_at"`
	UpdatedAt time.Time `yaml:"updated_at"`
}

type RoleFile struct {
	Name   string `yaml:"name"`
	Parent string `yaml:"parent,omitempty"`
	// Owner is the name of the owning team; Lock is inherit, locked or
	// unlocked. Files of older exports have neither: an existing role then
	// keeps its owner and lock.
	Owner     string    `yaml:"owner,omitempty"`
	Lock      string    `yaml:"lock,omitempty"`
	CreatedAt time.Time `yaml:"created_at"`
	UpdatedAt time.Time `yaml:"updated_at"`
}

type PermissionFile struct {
	Name string `yaml:"name"`
}

// ToolSetFile does not hold the reported images: they are on another system's
// nodes.
type ToolSetFile struct {
	Name                  string `yaml:"name"`
	Description           string `yaml:"description,omitempty"`
	domain.ToolSetContent `yaml:",inline"`
}

// ProjectFile describes a project. Its name and team never change.
type ProjectFile struct {
	Name      string    `yaml:"name"`
	Team      string    `yaml:"team"`
	CreatedAt time.Time `yaml:"created_at"`
	UpdatedAt time.Time `yaml:"updated_at"`
}

type AgentRoleEntry struct {
	Role     string `yaml:"role"`
	Priority int    `yaml:"priority"`
}

type AgentPermissionEntry struct {
	Permission string `yaml:"permission"`
	ScopeTeam  string `yaml:"scope_team,omitempty"`
}

type AgentFile struct {
	Name        string                 `yaml:"name"`
	Team        string                 `yaml:"team"`
	Model       string                 `yaml:"model,omitempty"`
	Runtime     string                 `yaml:"runtime,omitempty"`
	Lead        string                 `yaml:"lead,omitempty"` // lead agent's name (org hierarchy)
	ToolSet     string                 `yaml:"tool_set,omitempty"`
	Project     string                 `yaml:"project,omitempty"` // project name
	Access      string                 `yaml:"access,omitempty"`  // "disabled" for a quarantined agent
	CreatedAt   time.Time              `yaml:"created_at"`
	UpdatedAt   time.Time              `yaml:"updated_at"`
	Roles       []AgentRoleEntry       `yaml:"roles,omitempty"`
	Permissions []AgentPermissionEntry `yaml:"permissions,omitempty"`
}

type DocumentFrontMatter struct {
	Title   string `yaml:"title"`
	Kind    string `yaml:"kind"`
	Role    string `yaml:"role,omitempty"`
	Agent   string `yaml:"agent,omitempty"`
	Team    string `yaml:"team,omitempty"`    // team_memory
	Project string `yaml:"project,omitempty"` // project_memory
	// Author and UpdatedBy are the callers who created and last changed a
	// shared memory document. Only database imports keep them.
	Author    string `yaml:"author,omitempty"`
	UpdatedBy string `yaml:"updated_by,omitempty"`
	// Load is reference for memory documents left out of provisioning;
	// omitted (always) otherwise.
	Load      string    `yaml:"load,omitempty"`
	CreatedAt time.Time `yaml:"created_at"`
	UpdatedAt time.Time `yaml:"updated_at"`
}

type TaskFile struct {
	Title       string    `yaml:"title"`
	Team        string    `yaml:"team"`
	Agent       string    `yaml:"agent,omitempty"`
	Status      string    `yaml:"status"`
	CreatedAt   time.Time `yaml:"created_at"`
	UpdatedAt   time.Time `yaml:"updated_at"`
	Description string    `yaml:"description,omitempty"`
}

// MarshalFrontMatter writes YAML front-matter + body content.
func MarshalFrontMatter(fm *DocumentFrontMatter, body string) ([]byte, error) {
	header, err := yaml.Marshal(fm)
	if err != nil {
		return nil, fmt.Errorf("marshal front matter: %w", err)
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(header)
	buf.WriteString("---\n")
	buf.WriteString(body)
	return buf.Bytes(), nil
}

// UnmarshalFrontMatter parses YAML front-matter delimited by "---" and returns
// the front matter and remaining body content.
func UnmarshalFrontMatter(r io.Reader) (*DocumentFrontMatter, string, error) {
	scanner := bufio.NewScanner(r)

	// Expect first line to be "---"
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return nil, "", fmt.Errorf("expected front matter delimiter '---'")
	}

	var fmLines []string
	var closingFound bool
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			closingFound = true
			break
		}
		fmLines = append(fmLines, line)
	}
	if !closingFound {
		return nil, "", fmt.Errorf("front matter closing delimiter '---' not found")
	}

	var fm DocumentFrontMatter
	if err := yaml.Unmarshal([]byte(strings.Join(fmLines, "\n")), &fm); err != nil {
		return nil, "", fmt.Errorf("unmarshal front matter: %w", err)
	}

	var bodyLines []string
	for scanner.Scan() {
		bodyLines = append(bodyLines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return nil, "", fmt.Errorf("read body: %w", err)
	}

	return &fm, strings.Join(bodyLines, "\n"), nil
}
