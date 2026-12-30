// SPDX-License-Identifier: Apache-2.0

// Package localseed sets up a new database for local WorkFort mode from the
// seed file (workfort.local-seed/v1) that Pylon writes for each service.
//
// The file holds plaintext keys, so errors and logs never quote any of it. They
// only name the field at fault.
package localseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/log"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/id"
	"github.com/Work-Fort/Hive/internal/policy"
)

const (
	// Schema is the only supported seed version.
	Schema = "workfort.local-seed/v1"
	// DefaultPath is where the seed volume is mounted.
	DefaultPath = "/seed/seed.json"
	// WorkerTeam is the team that the import creates for local workers.
	WorkerTeam = "local-workers"

	service  = "hive"
	maxBytes = 1 << 20

	roleSuperAdmin  = "super_admin"
	roleAdmin       = "admin"
	roleLocalWorker = "local-worker"
	// roleAuthKeeper keeps ChatGPT sign-ins. An account's keeper field, not
	// the policy, gives it access.
	roleAuthKeeper = "auth-keeper"

	flowUsername  = "flow"
	teamRead      = "team:read"
	directoryRead = "directory:read"
)

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	adminCapabilities = []string{"agent:manage"}
	// flowCapabilities are for the Flow service alone, not for other admins:
	// it also reads /v1/directory/teams and all of /v1/directory/principals.
	flowCapabilities = append([]string{"agent:manage"}, flowReadCapabilities...)
	// flowReadCapabilities are those that older seeds lacked. The repair adds
	// them.
	flowReadCapabilities = []string{teamRead, directoryRead}

	keeperCapabilities = []string{"account:keep"}
	workerCapabilities = []string{"role:read", "memory:read", "memory:write", "task:read", "task:write"}
)

// seed holds the fields that Hive uses.
type seed struct {
	Schema  string `json:"schema"`
	Service string `json:"service"`
	OIDC    struct {
		Issuer   string `json:"issuer"`
		JWKSURL  string `json:"jwks_url"`
		Audience string `json:"audience"`
	} `json:"oidc"`
	Human struct {
		Sub      string `json:"sub"`
		Username string `json:"username"`
		Role     string `json:"role"`
	} `json:"human"`
	Identities   []identity `json:"identities"`
	WorkerPolicy struct {
		PrincipalPrefix string `json:"principal_prefix"`
		Role            string `json:"role"`
	} `json:"worker_policy"`
	Peers struct {
		// Flow is optional.
		Flow *FlowPeer `json:"flow"`
	} `json:"peers"`
}

type identity struct {
	Username string   `json:"username"`
	Type     string   `json:"type"`
	Role     string   `json:"role"`
	Keys     []string `json:"keys"`
}

// isFlowService reports whether i is Pylon's identity for the Flow service. An
// agent, or another admin, that merely resembles it is not.
func (i identity) isFlowService() bool {
	return i.Role == roleAdmin && i.Type == "service" && i.Username == flowUsername
}

// Store is what the importer needs from the database.
type Store = domain.LocalModeStore

// Apply imports the seed at path on the first start. Once the database has, or
// ever had, a policy, the file is not read. An uninitialized database without a
// valid seed is an error: local mode never runs without a policy.
//
// The seed's Flow peer goes to the file flowPath, not to the database, which
// holds no plaintext keys. It is written just before the import commits, so an
// initialized database never lacks it; a file left by an import that then
// failed is replaced by the next one.
func Apply(ctx context.Context, store Store, path, flowPath string) error {
	done, err := store.PolicyInitialized(ctx)
	if err != nil {
		return err
	}
	if !done {
		s, err := load(path)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the database has no policy and there is no seed file at %s", path)
		}
		if err != nil {
			return fmt.Errorf("seed file %s: %w", path, err)
		}
		imp, err := s.build()
		if err != nil {
			return fmt.Errorf("seed file %s: %w", path, err)
		}
		err = store.ImportLocalSeed(ctx, imp, func() error {
			if err := saveFlowPeer(flowPath, s.Peers.Flow); err != nil {
				return fmt.Errorf("save the Flow runtime settings: %w", err)
			}
			return nil
		})
		if err == nil {
			log.Info("seed imported", "path", path, "keys", len(imp.Keys))
			return nil
		}
		// Another daemon may have been faster.
		if !errors.Is(err, domain.ErrAlreadyInitialized) {
			return fmt.Errorf("import seed: %w", err)
		}
	}
	log.Info("seed ignored: already initialized")
	return nil
}

// load reads and checks the seed at path. The error wraps fs.ErrNotExist if
// there is none.
func load(path string) (*seed, error) {
	data, err := readPrivate(path, maxBytes)
	if err != nil {
		return nil, err
	}

	var s seed
	if err := json.Unmarshal(data, &s); err != nil {
		// The decoder's own message may quote the file.
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			return nil, errors.New("a field has the wrong JSON type")
		}
		return nil, errors.New("not valid JSON")
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *seed) validate() error {
	if s.Schema != Schema {
		return fmt.Errorf("schema must be %q", Schema)
	}
	if s.Service != service {
		return fmt.Errorf("service must be %q", service)
	}
	if hiveauth.CheckHTTPURL(s.OIDC.Issuer) != nil {
		return errors.New("oidc.issuer must be an http or https URL")
	}
	if hiveauth.CheckHTTPURL(s.OIDC.JWKSURL) != nil {
		return errors.New("oidc.jwks_url must be an http or https URL")
	}
	if s.OIDC.Audience == "" || strings.TrimSpace(s.OIDC.Audience) != s.OIDC.Audience {
		return errors.New("oidc.audience is missing or invalid")
	}

	prefix := s.WorkerPolicy.PrincipalPrefix
	if !nameRe.MatchString(prefix) {
		return errors.New("worker_policy.principal_prefix is missing or invalid")
	}
	if s.WorkerPolicy.Role != roleLocalWorker {
		return fmt.Errorf("worker_policy.role must be %q", roleLocalWorker)
	}

	// The subject is used as a policy principal.
	sub := s.Human.Sub
	if sub == "" || strings.Contains(sub, "*") || strings.HasPrefix(sub, "group:") || strings.HasPrefix(sub, prefix) ||
		strings.ContainsFunc(sub, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return errors.New("human.sub is missing or invalid")
	}
	if strings.TrimSpace(s.Human.Username) == "" {
		return errors.New("human.username is missing")
	}
	if s.Human.Role != roleSuperAdmin {
		return fmt.Errorf("human.role must be %q", roleSuperAdmin)
	}

	if s.Peers.Flow != nil {
		if err := s.Peers.Flow.validate(); err != nil {
			return fmt.Errorf("peers.flow: %w", err)
		}
	}

	if s.Identities == nil {
		return errors.New("identities is missing")
	}
	names := map[string]bool{sub: true, s.Human.Username: true}
	keys := map[string]bool{}
	for i, ident := range s.Identities {
		field := fmt.Sprintf("identities[%d]", i)
		if !nameRe.MatchString(ident.Username) {
			return fmt.Errorf("%s.username is missing or invalid", field)
		}
		if names[ident.Username] {
			return fmt.Errorf("%s.username is a duplicate", field)
		}
		names[ident.Username] = true
		if ident.Type != "service" && ident.Type != "agent" {
			return fmt.Errorf("%s.type must be \"service\" or \"agent\"", field)
		}
		switch ident.Role {
		case "":
			return fmt.Errorf("%s.role is missing", field)
		case roleAdmin, roleAuthKeeper:
			// It would get the workers' rights on top of its own.
			if strings.HasPrefix(ident.Username, prefix) {
				return fmt.Errorf("%s.username must not start with worker_policy.principal_prefix", field)
			}
		default: // build skips a role that a newer Pylon may know
		}
		for j, key := range ident.Keys {
			if _, _, err := hiveauth.ParseAPIKey(key); err != nil {
				return fmt.Errorf("%s.keys[%d] is not a valid hvk_ key", field, j)
			}
			if k := strings.ToLower(key); keys[k] {
				return fmt.Errorf("%s.keys[%d] is a duplicate", field, j)
			} else {
				keys[k] = true
			}
		}
	}
	return nil
}

// build turns a valid seed into the database rows.
func (s *seed) build() (*domain.LocalSeed, error) {
	team := &domain.Team{ID: id.New("tm"), Name: WorkerTeam}
	out := &domain.LocalSeed{
		LocalMode: domain.LocalMode{
			Issuer:       s.OIDC.Issuer,
			JWKSURL:      s.OIDC.JWKSURL,
			Audience:     s.OIDC.Audience,
			HumanSub:     s.Human.Sub,
			WorkerPrefix: s.WorkerPolicy.PrincipalPrefix,
			WorkerTeamID: team.ID,
		},
		Team: team,
	}
	var admins, flow []string
	workers := []string{s.WorkerPolicy.PrincipalPrefix + "*"}
	for i, ident := range s.Identities {
		// The scopes keep the keys at these rights if the policy changes.
		var scopes []string
		switch ident.Role {
		case roleAdmin:
			if ident.isFlowService() {
				scopes = flowCapabilities
				flow = append(flow, ident.Username)
			} else {
				scopes = adminCapabilities
				admins = append(admins, ident.Username)
			}
		case roleAuthKeeper:
			scopes = keeperCapabilities
		case roleLocalWorker:
			scopes = workerCapabilities
			if !strings.HasPrefix(ident.Username, s.WorkerPolicy.PrincipalPrefix) {
				workers = append(workers, ident.Username)
			}
			out.Agents = append(out.Agents, &domain.Agent{ID: ident.Username, Name: ident.Username, TeamID: team.ID})
		default:
			role := ident.Role
			if !nameRe.MatchString(role) { // a key in the wrong field, for example
				role = "(invalid)"
			}
			log.Warn("seed identity skipped: this Hive does not know its role", "username", ident.Username, "role", role)
			continue
		}
		for j, key := range ident.Keys {
			prefix, hash, err := hiveauth.ParseAPIKey(key)
			if err != nil {
				return nil, fmt.Errorf("identities[%d].keys[%d]: %w", i, j, err)
			}
			out.Keys = append(out.Keys, &domain.APIKey{
				ID:        id.New("ak"),
				Name:      fmt.Sprintf("seed:%s:%d", ident.Username, j),
				Principal: ident.Username,
				KeyPrefix: prefix,
				KeyHash:   hash,
				Scopes:    scopes,
			})
		}
	}

	addRule := func(team string, principals, capabilities []string, description string) {
		out.Rules = append(out.Rules, domain.PolicyRule{
			ID: policy.NewRuleID(), Team: team, Principals: principals, Capabilities: capabilities, Description: description,
		})
	}
	addRule("*", []string{s.Human.Sub}, []string{"*"}, "Local user (OIDC sub)")
	if len(flow) > 0 {
		addRule("*", flow, flowCapabilities, "Flow: manages agents and their API keys, reads the team and principal directories")
	}
	if len(admins) > 0 {
		addRule("*", admins, adminCapabilities, "Services that manage agents and their API keys")
	}
	addRule("self", workers, workerCapabilities, "Local workers")
	for _, r := range out.Rules {
		if err := policy.ValidateRule(policy.Rule{Team: r.Team, Principals: r.Principals, Capabilities: r.Capabilities}); err != nil {
			return nil, errors.New("generated policy is invalid")
		}
	}
	return out, nil
}
