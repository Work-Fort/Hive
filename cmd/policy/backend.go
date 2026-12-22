// SPDX-License-Identifier: Apache-2.0
package policy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Work-Fort/Hive/client"
	"github.com/Work-Fort/Hive/internal/cliclient"
	"github.com/Work-Fort/Hive/internal/config"
	hivedaemon "github.com/Work-Fort/Hive/internal/daemon"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/infra"
	internalpolicy "github.com/Work-Fort/Hive/internal/policy"
)

// backend abstracts REST (via the daemon, subject to the two-tier admin
// boundary) and direct database access (offline/bootstrap; equivalent to
// super-admin since it requires database credentials).
type backend interface {
	Policy(ctx context.Context) (*client.Policy, error)
	Evaluate(ctx context.Context, in client.PolicyEvaluateInput) (*client.PolicyDecision, error)
	Import(ctx context.Context, in client.PolicyImportInput) (*client.PolicyImportResult, error)

	ListGroups(ctx context.Context) ([]client.PolicyGroup, error)
	CreateGroup(ctx context.Context, in client.CreatePolicyGroupInput) (*client.PolicyGroup, error)
	UpdateGroup(ctx context.Context, name string, in client.UpdatePolicyGroupInput) (*client.PolicyGroup, error)
	DeleteGroup(ctx context.Context, name string) error
	AddMember(ctx context.Context, group, principal string) (*client.PolicyGroup, error)
	RemoveMember(ctx context.Context, group, principal string) error

	ListRules(ctx context.Context) ([]client.PolicyRule, error)
	CreateRule(ctx context.Context, in client.PolicyRuleInput) (*client.PolicyRule, error)
	UpdateRule(ctx context.Context, id string, in client.PolicyRuleInput) (*client.PolicyRule, error)
	DeleteRule(ctx context.Context, id string) error
}

func openBackend(cmd *cobra.Command, opts *cliclient.Options, dbFlag string) (backend, func(), error) {
	opts.Resolve(cmd)
	if f := cmd.Flags().Lookup("db"); f != nil && f.Changed {
		if strings.TrimSpace(dbFlag) == "" {
			return nil, nil, fmt.Errorf("--db value must not be empty")
		}
		return openDB(dbFlag)
	}
	if opts.HasRemoteConfig() {
		c, err := opts.RESTClient()
		if err != nil {
			return nil, nil, err
		}
		return restBackend{c}, func() {}, nil
	}
	dsn := strings.TrimSpace(os.Getenv("HIVE_DB"))
	if dsn == "" {
		dsn = filepath.Join(config.GetPaths().StateDir, "hive.db")
	}
	return openDB(dsn)
}

func openDB(dsn string) (backend, func(), error) {
	store, err := infra.Open(dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("open database: %w", err)
	}
	return dbBackend{store}, func() { _ = store.Close() }, nil
}

// --- REST ---

type restBackend struct{ c *client.Client }

func (b restBackend) Policy(ctx context.Context) (*client.Policy, error) { return b.c.GetPolicy(ctx) }
func (b restBackend) Evaluate(ctx context.Context, in client.PolicyEvaluateInput) (*client.PolicyDecision, error) {
	return b.c.EvaluatePolicy(ctx, in)
}
func (b restBackend) Import(ctx context.Context, in client.PolicyImportInput) (*client.PolicyImportResult, error) {
	return b.c.ImportPolicy(ctx, in)
}
func (b restBackend) ListGroups(ctx context.Context) ([]client.PolicyGroup, error) {
	return b.c.ListPolicyGroups(ctx)
}
func (b restBackend) CreateGroup(ctx context.Context, in client.CreatePolicyGroupInput) (*client.PolicyGroup, error) {
	return b.c.CreatePolicyGroup(ctx, in)
}
func (b restBackend) UpdateGroup(ctx context.Context, name string, in client.UpdatePolicyGroupInput) (*client.PolicyGroup, error) {
	return b.c.UpdatePolicyGroup(ctx, name, in)
}
func (b restBackend) DeleteGroup(ctx context.Context, name string) error {
	return b.c.DeletePolicyGroup(ctx, name)
}
func (b restBackend) AddMember(ctx context.Context, group, principal string) (*client.PolicyGroup, error) {
	return b.c.AddPolicyGroupMember(ctx, group, principal)
}
func (b restBackend) RemoveMember(ctx context.Context, group, principal string) error {
	return b.c.RemovePolicyGroupMember(ctx, group, principal)
}
func (b restBackend) ListRules(ctx context.Context) ([]client.PolicyRule, error) {
	return b.c.ListPolicyRules(ctx)
}
func (b restBackend) CreateRule(ctx context.Context, in client.PolicyRuleInput) (*client.PolicyRule, error) {
	return b.c.CreatePolicyRule(ctx, in)
}
func (b restBackend) UpdateRule(ctx context.Context, id string, in client.PolicyRuleInput) (*client.PolicyRule, error) {
	return b.c.UpdatePolicyRule(ctx, id, in)
}
func (b restBackend) DeleteRule(ctx context.Context, id string) error {
	return b.c.DeletePolicyRule(ctx, id)
}

// --- direct DB ---

type dbBackend struct{ s domain.Store }

func toClientGroup(g domain.PolicyGroup, guard *internalpolicy.Guard) client.PolicyGroup {
	c, u := g.CreatedAt, g.UpdatedAt
	members := g.Members
	if members == nil {
		members = []string{}
	}
	return client.PolicyGroup{
		Name: g.Name, Description: g.Description,
		Protected: g.Protected || (guard != nil && guard.IsProtectedGroup(g.Name)),
		Members:   members, CreatedAt: &c, UpdatedAt: &u,
	}
}

func toClientRule(r domain.PolicyRule) client.PolicyRule {
	c, u := r.CreatedAt, r.UpdatedAt
	return client.PolicyRule{
		ID: r.ID, Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities,
		Description: r.Description, CreatedAt: &c, UpdatedAt: &u,
	}
}

func (b dbBackend) Policy(ctx context.Context) (*client.Policy, error) {
	snap, err := b.s.GetPolicySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	principals, err := b.s.ListOIDCPrincipals(ctx)
	if err != nil {
		return nil, err
	}
	guard := internalpolicy.NewGuardWithContext(snap, nil, principals, nil)
	out := &client.Policy{Source: "db", Revision: snap.Revision, BootstrapAdmins: []string{}, Groups: []client.PolicyGroup{}, Rules: []client.PolicyRule{}}
	for _, g := range snap.Groups {
		out.Groups = append(out.Groups, toClientGroup(g, guard))
	}
	for _, r := range snap.Rules {
		out.Rules = append(out.Rules, toClientRule(r))
	}
	return out, nil
}

func (b dbBackend) Evaluate(ctx context.Context, in client.PolicyEvaluateInput) (*client.PolicyDecision, error) {
	if !internalpolicy.IsKnownCapability(in.Capability) {
		return nil, fmt.Errorf("unknown capability %q", in.Capability)
	}
	snap, err := b.s.GetPolicySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	subject := in.Subject
	if subject == "" {
		subject = in.Username
	}
	pol := internalpolicy.FromSnapshot(snap)
	idx := pol.MatchRuleWithAuthMethod(subject, in.Username, in.Groups, in.AuthMethod, in.Capability, in.Team, in.CallerTeam)
	if idx < 0 {
		authz := hivedaemon.NewAuthzServiceWithPolicy(b.s, staticPolicy{pol})
		src, err := authz.EvaluateBundles(ctx, subject, in.Username, in.AuthMethod, in.Capability, in.Team, in.CallerTeam)
		if err != nil {
			return nil, err
		}
		if src != nil {
			return &client.PolicyDecision{Allowed: true, Reason: fmt.Sprintf("allowed by %s (bundle %s, grant %s)", src.Assignment, src.Bundle, src.Grant.Permission)}, nil
		}
		return &client.PolicyDecision{Allowed: false, Reason: "no matching rule or bundle assignment (default deny; bootstrap admins are not visible offline)"}, nil
	}
	return &client.PolicyDecision{Allowed: true, Reason: "allowed by rule " + snap.Rules[idx].ID}, nil
}

// staticPolicy serves one policy to the offline evaluation.
type staticPolicy struct{ p *internalpolicy.Policy }

func (s staticPolicy) Current() *internalpolicy.Policy { return s.p }

func (b dbBackend) Import(ctx context.Context, in client.PolicyImportInput) (*client.PolicyImportResult, error) {
	doc, err := internalpolicy.Parse([]byte(in.Document))
	if err != nil {
		return nil, fmt.Errorf("invalid policy document: %w", err)
	}
	var suite *internalpolicy.TestSuite
	if strings.TrimSpace(in.Tests) != "" {
		if suite, err = internalpolicy.ParseTestSuite([]byte(in.Tests)); err != nil {
			return nil, fmt.Errorf("invalid tests document: %w", err)
		}
	}
	current, err := b.s.GetPolicySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	rep := internalpolicy.PlanImport(doc, current, internalpolicy.ImportOptions{Replace: in.Replace}, suite)
	res := &client.PolicyImportResult{
		DryRun: in.DryRun, Revision: current.Revision,
		Groups: len(rep.Snapshot.Groups), Rules: len(rep.Snapshot.Rules),
		CasesChecked: rep.CasesChecked, StructuralDiff: rep.StructuralDiff,
	}
	for _, m := range rep.Mismatches {
		res.Mismatches = append(res.Mismatches, client.PolicyParityMismatch{
			Case: client.PolicyParityCase{
				Name: m.Case.Name, Subject: m.Case.Subject, Username: m.Case.Username, Groups: m.Case.Groups,
				AuthMethod: m.Case.AuthMethod, Capability: m.Case.Capability, Team: m.Case.Team, CallerTeam: m.Case.CallerTeam,
			},
			Want: m.Want, Got: m.Got,
		})
	}
	for _, f := range rep.TestFailures {
		res.TestFailures = append(res.TestFailures, fmt.Sprintf("%s: got %s, want %s", f.Name, f.Got, f.Want))
	}
	if !rep.OK() && !in.DryRun {
		return res, fmt.Errorf("decision parity check failed (%d mismatches, %d test failures); nothing applied", len(rep.Mismatches), len(rep.TestFailures))
	}
	if in.DryRun {
		return res, nil
	}
	rev, err := b.s.ReplacePolicy(ctx, rep.Snapshot)
	if err != nil {
		return nil, err
	}
	res.Applied = true
	res.Revision = rev
	return res, nil
}

func (b dbBackend) ListGroups(ctx context.Context) ([]client.PolicyGroup, error) {
	p, err := b.Policy(ctx)
	if err != nil {
		return nil, err
	}
	return p.Groups, nil
}

func (b dbBackend) getGroup(ctx context.Context, name string) (*client.PolicyGroup, error) {
	g, err := b.s.GetPolicyGroup(ctx, name)
	if err != nil {
		return nil, err
	}
	out := toClientGroup(*g, nil)
	return &out, nil
}

func (b dbBackend) CreateGroup(ctx context.Context, in client.CreatePolicyGroupInput) (*client.PolicyGroup, error) {
	for _, m := range in.Members {
		if err := internalpolicy.ValidateGroupMember(m); err != nil {
			return nil, err
		}
	}
	g := &domain.PolicyGroup{Name: in.Name, Description: in.Description, Protected: in.Protected, Members: in.Members}
	if err := b.s.CreatePolicyGroup(ctx, g); err != nil {
		return nil, err
	}
	return b.getGroup(ctx, in.Name)
}

func (b dbBackend) UpdateGroup(ctx context.Context, name string, in client.UpdatePolicyGroupInput) (*client.PolicyGroup, error) {
	g, err := b.s.GetPolicyGroup(ctx, name)
	if err != nil {
		return nil, err
	}
	if in.Description != nil {
		g.Description = *in.Description
	}
	if in.Protected != nil {
		g.Protected = *in.Protected
	}
	if err := b.s.UpdatePolicyGroup(ctx, g); err != nil {
		return nil, err
	}
	return b.getGroup(ctx, name)
}

func (b dbBackend) DeleteGroup(ctx context.Context, name string) error {
	return b.s.DeletePolicyGroup(ctx, name)
}

func (b dbBackend) AddMember(ctx context.Context, group, principal string) (*client.PolicyGroup, error) {
	if err := internalpolicy.ValidateGroupMember(principal); err != nil {
		return nil, err
	}
	if err := b.s.AddPolicyGroupMember(ctx, group, principal); err != nil {
		return nil, err
	}
	return b.getGroup(ctx, group)
}

func (b dbBackend) RemoveMember(ctx context.Context, group, principal string) error {
	return b.s.RemovePolicyGroupMember(ctx, group, principal)
}

func (b dbBackend) ListRules(ctx context.Context) ([]client.PolicyRule, error) {
	p, err := b.Policy(ctx)
	if err != nil {
		return nil, err
	}
	return p.Rules, nil
}

func ruleFromInput(in client.PolicyRuleInput) (domain.PolicyRule, error) {
	r := domain.PolicyRule{Team: strings.TrimSpace(in.Team), Principals: in.Principals, Capabilities: in.Capabilities, Description: in.Description}
	if err := internalpolicy.ValidateRule(internalpolicy.Rule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities}); err != nil {
		return r, fmt.Errorf("invalid rule%s", err)
	}
	return r, nil
}

func (b dbBackend) CreateRule(ctx context.Context, in client.PolicyRuleInput) (*client.PolicyRule, error) {
	r, err := ruleFromInput(in)
	if err != nil {
		return nil, err
	}
	r.ID = internalpolicy.NewRuleID()
	if err := b.s.CreatePolicyRule(ctx, &r); err != nil {
		return nil, err
	}
	out := toClientRule(r)
	return &out, nil
}

func (b dbBackend) UpdateRule(ctx context.Context, id string, in client.PolicyRuleInput) (*client.PolicyRule, error) {
	r, err := ruleFromInput(in)
	if err != nil {
		return nil, err
	}
	existing, err := b.s.GetPolicyRule(ctx, id)
	if err != nil {
		return nil, err
	}
	r.ID, r.CreatedAt = existing.ID, existing.CreatedAt
	if err := b.s.UpdatePolicyRule(ctx, &r); err != nil {
		return nil, err
	}
	out := toClientRule(r)
	return &out, nil
}

func (b dbBackend) DeleteRule(ctx context.Context, id string) error {
	return b.s.DeletePolicyRule(ctx, id)
}

// clientPolicyToInternal converts a fetched policy into an evaluable Policy.
func clientPolicyToInternal(p *client.Policy) *internalpolicy.Policy {
	out := &internalpolicy.Policy{Groups: map[string][]string{}}
	for _, g := range p.Groups {
		out.Groups[g.Name] = append([]string{}, g.Members...)
	}
	for _, r := range p.Rules {
		out.Hive = append(out.Hive, internalpolicy.Rule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities})
	}
	return out
}
