// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/metrics"
	"github.com/Work-Fort/Hive/internal/policy"
	"github.com/Work-Fort/Hive/internal/replace"
	"github.com/Work-Fort/Hive/internal/rollout"
)

// ServerConfig holds configuration for the HTTP server(s).
type ServerConfig struct {
	Bind            string
	Port            int
	Version         string
	OIDCValidator   hiveauth.Validator
	APIKeyValidator hiveauth.Validator
	MTLSConfig      *hiveauth.MTLSConfig
	// Policy is the active policy provider: *policy.DBProvider (default) or
	// *policy.Reloader (deprecated --policy-file). Nil = legacy mode (tests).
	Policy policy.Provider
	// BootstrapAdmins are immutable super-admin principals (--bootstrap-admin).
	BootstrapAdmins []string
	// BundleRules marks shared bundles privileged; nil uses Hive's
	// privileged capabilities and policy.DefaultPrivilegedPermissions.
	BundleRules *policy.BundleRules
	// BundlesMaxAge is the max_age of GET /v1/policy/shared/bundles; zero
	// means DefaultBundlesMaxAge.
	BundlesMaxAge time.Duration
	// LocalHumanSub is the token sub of the seeded local user. No other
	// identity may use that name.
	LocalHumanSub string
	// LocalWorkers is set in local mode only (see AuthzOptions).
	LocalWorkers *domain.LocalMode
	Health       *HealthService
	Store        domain.Store
	Provisioning *ProvisioningService
	UIAssets     fs.FS
	// Replacements replaces agents through Nexus; nil disables it.
	Replacements *replace.Service
	// RuntimeImages is the runtime → tool set → image map in the database.
	// Nil: a catalog of Store.
	RuntimeImages *replace.RuntimeImageCatalog
	// RuntimeEnv is the environment variables of each runtime in the
	// database. Nil: that of Replacements, else a catalog of Store.
	RuntimeEnv *replace.RuntimeEnvCatalog
	// Wake wakes persistent agents. Nil: Replacements, which wakes them
	// through Nexus.
	Wake *replace.Service
	// Rollouts runs account rollouts. When nil, one is created that plans and
	// records rollouts but does not work them off.
	Rollouts *rollout.Service
	// Metrics records requests and authorization denials. Nil: not recorded.
	Metrics *metrics.Metrics
	// PublicURL is the address at which a person opens Hive's pages (validated,
	// no trailing slash; "" = unset): the base of the url of a model issue.
	PublicURL string
	// MaxAttachmentBytes is the size limit of a file attached to a document;
	// zero means domain.DefaultMaxAttachmentBytes.
	MaxAttachmentBytes int64
	// AttachmentObjects keeps attachments in an object storage or in files.
	// Nil: in the database.
	AttachmentObjects *AttachmentObjects
	// OIDCIssuer is the issuer of the people Hive knows. Delegated calls for
	// another issuer's subject are refused; without one all of them are.
	OIDCIssuer string
	// Drives returns the keyed drive API of a Nexus node. Nil: Hive can't
	// create drives.
	Drives func(nodeURL string) (NexusDrives, error)
	// ProvisioningLimits bounds the runtimes of provisioned agents.
	ProvisioningLimits ProvisioningLimits
	// Enrollments retires the credentials of an agent before it is cleaned
	// up. Nil: Enrollment.
	Enrollments AgentEnrollments
	// Enrollment gives agents their credentials. Nil: only by hand.
	Enrollment *EnrollmentService

	// streamsEnd is closed when a server shuts down, which otherwise waits for
	// open event streams. Nil: never.
	streamsEnd <-chan struct{}
	// streamCheck is how often an idle event stream sends a comment and checks
	// its caller again; zero means defaultStreamCheck.
	streamCheck time.Duration
	// pauseWait is how long a watch of the pauses waits for a change; zero means
	// defaultPauseWait.
	pauseWait time.Duration
}

// buildMux constructs the shared HTTP handler mux (REST, health, and MCP) and
// the AuthzService used across both main and mTLS listeners.
func buildMux(cfg ServerConfig) *http.ServeMux {
	mux, _ := buildAPI(cfg)
	return mux
}

// buildAPI is buildMux that also returns the Huma API, for tests that check
// every registered operation.
func buildAPI(cfg ServerConfig) (*http.ServeMux, huma.API) {
	if cfg.Enrollment == nil {
		cfg.Enrollment = NewEnrollmentService(cfg.Store, EnrollmentOptions{})
	}
	if cfg.Enrollments == nil {
		cfg.Enrollments = cfg.Enrollment
	}
	mux := http.NewServeMux()
	// Every route writes memory through the memory switch.
	cfg.Store = guardMemoryWrites(cfg.Store)

	// Huma API — registers /openapi and /docs automatically on the mux.
	humaCfg := huma.DefaultConfig("Hive API", "1.0.0")
	humaCfg.Transformers = append(humaCfg.Transformers, hideHandoffInput)
	// Both types have the same name and JSON; the schema is the message's.
	humaCfg.Components.Schemas.RegisterTypeAlias(reflect.TypeFor[domain.ModelContextMetadata](), reflect.TypeFor[hivev1.ModelContextMetadata]())
	api := humago.New(mux, humaCfg)

	authz := NewAuthzServiceWithOptions(cfg.Store, AuthzOptions{
		BundleRules:     cfg.BundleRules,
		Provider:        cfg.Policy,
		BootstrapAdmins: cfg.BootstrapAdmins,
		LocalWorkers:    cfg.LocalWorkers,
		ReservedHumans:  nonEmpty(cfg.LocalHumanSub),
		Nodes:           cfg.Enrollment.Nodes,
	})

	// REST API routes via Huma
	registerTeamRoutes(api, cfg.Store, authz)
	registerRoleRoutes(api, cfg.Store, authz)
	registerRoleOwnerLockRoutes(api, cfg.Store, authz)
	registerRoleGrantRoutes(api, cfg.Store, authz)
	registerBasePromptRoutes(api, cfg.Store, authz)
	registerDocumentRoutes(api, cfg.Store, authz)
	registerAttachmentRoutes(api, cfg.Store, authz, cfg.AttachmentObjects, maxAttachmentBytes(cfg.MaxAttachmentBytes))
	registerAttachmentUploadRoutes(api, cfg.Store, authz, cfg.AttachmentObjects, maxAttachmentBytes(cfg.MaxAttachmentBytes))
	registerRevisionRoutes(api, cfg.Store, authz)
	registerDeletedDocumentRoutes(api, cfg.Store, authz)
	registerRefRoutes(api, cfg.Store, authz)
	registerTeamMemoryRoutes(api, cfg.Store, authz)
	registerMemorySearchRoute(api, cfg.Store, authz)
	registerMemoryReviewRoutes(api, cfg.Store, authz)
	registerMemoryCountsRoute(api, cfg.Store, authz)
	registerUsageRoutes(api, cfg.Store, authz)
	registerProjectRoutes(api, cfg.Store, authz)
	registerProjectLeadRoutes(api, cfg.Store, authz)
	registerProjectProvisioningRoutes(api, cfg, authz)
	registerHandoffRoutes(api, cfg.Store, authz)
	registerAgentRoutes(api, cfg.Store, cfg.Provisioning, authz, &agentDeleter{
		store: cfg.Store, authz: authz, enrollment: cfg.Enrollment, vms: cmp.Or(cfg.Replacements, cfg.Wake),
	})
	registerLoadedDocumentsRoutes(api, cfg.Store, authz)
	registerTaskRoutes(api, cfg.Store, authz)
	registerPermissionRoutes(api, cfg.Store, authz)
	registerPermissionEntityRoutes(api, cfg.Store, authz)
	registerAPIKeyRoutes(api, cfg.Store, authz)
	registerPolicyRoutes(api, cfg.Store, authz)
	registerSetupGrantRoutes(api, cfg.Store, authz)
	registerPolicyBundleRoutes(api, cfg.Store, authz, authz.bundleRules, cfg.BundlesMaxAge)
	registerCatalogRoutes(api, cfg.Store, authz)
	registerSignInRoutes(api, cfg.Store, authz)
	profiles := NewProfileService(cfg.Store)
	if cfg.Provisioning != nil {
		profiles = cfg.Provisioning.Profiles()
	}
	registerProfileRoutes(api, cfg.Store, profiles, authz)
	registerModelIssueRoutes(api, cfg.Store, authz, cfg.PublicURL)
	registerReplacementRoutes(api, cfg.Store, cfg.Replacements, cfg.Wake, profiles, authz)
	registerToolSetRoutes(api, cfg.Store, cfg.Replacements, authz)
	runtimeImages := cfg.RuntimeImages
	if runtimeImages == nil {
		runtimeImages = replace.NewRuntimeImageCatalog(cfg.Store)
	}
	registerRuntimeImageRoutes(api, cfg.Replacements, runtimeImages, authz)
	runtimeEnv := cfg.RuntimeEnv
	if runtimeEnv == nil && cfg.Replacements != nil {
		runtimeEnv = cfg.Replacements.EnvCatalog
	}
	if runtimeEnv == nil {
		runtimeEnv = replace.NewRuntimeEnvCatalog(cfg.Store)
	}
	registerRuntimeEnvRoutes(api, runtimeEnv, authz)
	registerKeeperSettingsRoutes(api, cfg.Store, authz)
	registerToolAccountRoutes(api, cfg.Store, authz)
	rollouts := cfg.Rollouts
	if rollouts == nil {
		var holds rollout.Holds
		if cfg.Replacements != nil && cfg.Replacements.Holds != nil {
			holds = cfg.Replacements.Holds
		}
		rollouts = NewRollouts(cfg.Store, profiles, cfg.Replacements, holds)
	}
	// Pending agents of account rollouts are verified by their reports.
	profiles.OnAppliedReported(rollouts.AppliedReported)
	registerRolloutRoutes(api, cfg.Store, rollouts, authz)
	registerCommandRoutes(api, cfg.Store, profiles, authz)
	registerDirectoryRoutes(api, cfg.Store, authz, cfg.LocalHumanSub)
	registerPreferenceRoutes(api, cfg.Store)
	registerDeviceRoutes(api, cfg.Store, authz)
	registerAuthzInvalidationRoutes(api, cfg.Store, authz, cmp.Or(cfg.streamCheck, defaultStreamCheck), cfg.streamsEnd)
	registerFleetPauseRoutes(api, cfg.Store, authz, cmp.Or(cfg.pauseWait, defaultPauseWait), cfg.streamsEnd)

	// Health & Micro-UI discovery/assets
	mux.HandleFunc("GET /v1/health", HandleHealth(cfg.Health))
	registerUIRoutes(mux, cfg.UIAssets, cfg.Version)

	// MCP server — raw handler (JSON-RPC 2.0, not REST)
	mcpHandler := NewMCPHandler(MCPDeps{
		Store:         cfg.Store,
		Provisioning:  cfg.Provisioning,
		Authz:         authz,
		Metrics:       cfg.Metrics,
		RuntimeImages: runtimeImages,
		RuntimeEnv:    runtimeEnv,

		MaxAttachmentBytes: cfg.MaxAttachmentBytes,
		AttachmentObjects:  cfg.AttachmentObjects,
	})
	mux.Handle("/mcp", mcpHandler)

	return mux, api
}

// Handlers are the HTTP handlers of Hive, without listeners.
type Handlers struct {
	// Main authenticates with OIDC tokens and API keys. It serves without
	// authentication only if neither validator is configured.
	Main http.Handler
	// MTLS authenticates with client certificates. It has to be served with
	// MTLSConfig. Both are nil without ServerConfig.MTLSConfig.
	MTLS       http.Handler
	MTLSConfig *tls.Config
	// CloseStreams ends the open event streams and watches, which a server
	// that shuts down otherwise waits for. It may be called again.
	CloseStreams func()
}

// NewHandlers constructs the handlers. ServerConfig's Bind, Port and
// MTLSConfig.Addr are not used.
func NewHandlers(cfg ServerConfig) (*Handlers, error) {
	end := make(chan struct{})
	cfg.streamsEnd = end
	if cfg.Enrollment == nil {
		cfg.Enrollment = NewEnrollmentService(cfg.Store, EnrollmentOptions{})
	}
	mux := buildMux(cfg)

	var main http.Handler = mux
	if cfg.OIDCValidator != nil || cfg.APIKeyValidator != nil {
		mw := hiveauth.NewMiddleware(hiveauth.MiddlewareOptions{
			JWTValidator:        cfg.OIDCValidator,
			APIKeyValidator:     cfg.APIKeyValidator,
			ReservedSubject:     cfg.LocalHumanSub,
			OnOIDCAuthenticated: oidcObserverFor(cfg.Store),
			AgentExists:         agentExistsFor(cfg.Store),
			AgentAccessDenied:   agentAccessDeniedFor(cfg.Store),
		})
		main = publicPathSkip(mw(mux), mux)
	}
	h := &Handlers{
		Main:         instrument(cfg.Metrics, mux, main),
		CloseStreams: sync.OnceFunc(func() { close(end) }),
	}
	if cfg.MTLSConfig == nil {
		return h, nil
	}

	reloader, err := hiveauth.NewMTLSReloader(*cfg.MTLSConfig)
	if err != nil {
		return nil, fmt.Errorf("init mtls listener: %w", err)
	}
	mtlsMW := hiveauth.NewMiddleware(hiveauth.MiddlewareOptions{
		MTLSOnly: true,
		CheckCertificate: func(ctx context.Context, state *tls.ConnectionState) error {
			if !reloader.FromClientCA(state) {
				return errors.New("the certificate is only for node enrollment")
			}
			return cfg.Enrollment.CheckCertificate(ctx, state.VerifiedChains[0][0])
		},
		MTLSSANSuffix:     cfg.MTLSConfig.SANSuffix,
		ReservedSubject:   cfg.LocalHumanSub,
		AgentAccessDenied: agentAccessDeniedFor(cfg.Store),
	})
	h.MTLS = instrument(cfg.Metrics, mux, publicPathSkip(nodeEnrollment(cfg.Enrollment.Nodes, mux, mtlsMW(mux)), mux))
	h.MTLSConfig = reloader.TLSConfig()
	return h, nil
}

// NewServer creates and configures the primary HTTP server (OIDC Bearer JWT auth
// when OIDCValidator is configured, unauthenticated only if OIDCValidator is nil).
func NewServer(cfg ServerConfig) *http.Server {
	cfg.MTLSConfig = nil
	h, err := NewHandlers(cfg)
	if err != nil {
		panic(err) // only the mTLS handler can fail
	}
	return newHTTPServer(fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port), h.Main, h)
}

// NewServers constructs the primary HTTP server and, when cfg.MTLSConfig is set
// with a non-empty Addr, a dedicated TLS 1.3 mTLS server for agents and services.
func NewServers(cfg ServerConfig) (*http.Server, *http.Server, error) {
	if cfg.MTLSConfig != nil && cfg.MTLSConfig.Addr == "" {
		cfg.MTLSConfig = nil
	}
	h, err := NewHandlers(cfg)
	if err != nil {
		return nil, nil, err
	}
	mainSrv := newHTTPServer(fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port), h.Main, h)
	if h.MTLS == nil {
		return mainSrv, nil, nil
	}
	mtlsSrv := newHTTPServer(cfg.MTLSConfig.Addr, h.MTLS, h)
	mtlsSrv.TLSConfig = h.MTLSConfig
	return mainSrv, mtlsSrv, nil
}

// newHTTPServer creates a server that ends the event streams of h when it
// shuts down.
func newHTTPServer(addr string, handler http.Handler, h *Handlers) *http.Server {
	srv := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	srv.RegisterOnShutdown(h.CloseStreams)
	return srv
}

// nodeEnrollment serves the node enrollment routes to nodes, by their own
// enrollment certificate, and everything else through next. A peer that is no
// node gets the routes' own refusal.
func nodeEnrollment(nodes *hiveauth.NodeDirectory, mux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, hiveauth.NodeEnrollmentPath) {
			next.ServeHTTP(w, r)
			return
		}
		node, err := nodes.ClientNode(r.TLS)
		if err != nil {
			log.Warn("node enrollment refused", "err", err)
			node = ""
		}
		mux.ServeHTTP(w, r.WithContext(hiveauth.ContextWithNode(r.Context(), node)))
	})
}

// ListenAndServe starts the server on the configured address.
func ListenAndServe(srv *http.Server) error {
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", srv.Addr, err)
	}
	if srv.TLSConfig != nil {
		fmt.Printf("Hive mTLS listener listening on %s\n", ln.Addr())
		return srv.ServeTLS(ln, "", "")
	}
	fmt.Printf("Hive daemon listening on %s\n", ln.Addr())
	return srv.Serve(ln)
}

// oidcObserverFor returns the hook that records OIDC principals in store, or
// nil without a store.
func oidcObserverFor(store domain.Store) func(context.Context, hiveauth.Identity) {
	if store == nil {
		return nil
	}
	return newOIDCObserver(store).Observe
}

func nonEmpty(s ...string) []string {
	out := []string{}
	for _, x := range s {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// bundleRulesOrDefault returns rules, or Hive's defaults for nil.
func bundleRulesOrDefault(rules *policy.BundleRules) *policy.BundleRules {
	if rules != nil {
		return rules
	}
	r, err := policy.NewBundleRules(nil)
	if err != nil {
		panic(err) // the built-in defaults are valid
	}
	return r
}
