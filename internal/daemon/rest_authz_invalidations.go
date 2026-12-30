// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/charmbracelet/log"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"google.golang.org/protobuf/types/known/timestamppb"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

const (
	// defaultStreamCheck is how often an idle stream sends a comment; the
	// contract allows 15 seconds.
	defaultStreamCheck = 10 * time.Second
	// streamWriteTime is how long a write to a stream may take.
	streamWriteTime = 10 * time.Second
	// invalidationPageSize is how many events are read from the store at once.
	invalidationPageSize = 500
)

// AuthzInvalidationsInput is the query of a workfort.hive.v1
// StreamAuthzInvalidationsRequest.
type AuthzInvalidationsInput struct {
	AfterSeq uint64 `query:"after_seq" doc:"seq of the last event taken, or high_water_seq of the last GAP if none came after it"`
	Epoch    string `query:"epoch" maxLength:"255" doc:"epoch of that event"`
}

func registerAuthzInvalidationRoutes(api huma.API, store domain.Store, authz *AuthzService, check time.Duration, end <-chan struct{}) {
	huma.Register(api, huma.Operation{
		OperationID: "stream-authz-invalidations",
		Method:      http.MethodGet,
		Path:        "/v1/authz/invalidations/stream",
		Summary:     "Stream what may change the answers of authorization checks",
		Description: "Server-sent events, each a workfort.hive.v1 AuthzInvalidationEvent, for services that keep something open on the strength of " +
			"POST /v1/authz/check. An event has only IDs and is a hint to check again. Without after_seq and epoch, or when Hive can't go on from there, " +
			"the first event is a GAP: check everything again. Only for services with a global authz:check; people and agents get 403 whatever they hold.",
		Tags: []string{"Authorization"},
		Responses: map[string]*huma.Response{"200": {
			Description: "The events, in commit order",
			Content:     map[string]*huma.MediaType{"text/event-stream": {Schema: protoSchema(&hivev1.AuthzInvalidationEvent{})}},
		}},
	}, func(ctx context.Context, input *AuthzInvalidationsInput) (*huma.StreamResponse, error) {
		if err := authz.authorizeStream(ctx); err != nil {
			return nil, mapDomainErr(err)
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			r, w := humago.Unwrap(hc)
			s := &invalidationStream{
				store: store, authz: authz, check: check, end: end,
				w: w, rc: http.NewResponseController(w), epoch: input.Epoch, cursor: input.AfterSeq,
			}
			if err := s.run(r.Context()); err != nil && r.Context().Err() == nil {
				log.Warn("authz invalidation stream ended", "err", err)
			}
		}}, nil
	})
}

// authorizeStream is authorizeCheckingService with the policy as it is now.
func (a *AuthzService) authorizeStream(ctx context.Context) error {
	if err := a.syncPolicy(ctx); err != nil {
		return err
	}
	return a.authorizeCheckingService(ctx)
}

// invalidationStream is one open GET /v1/authz/invalidations/stream.
type invalidationStream struct {
	store domain.AuthzInvalidationStore
	authz *AuthzService
	check time.Duration
	end   <-chan struct{}
	w     http.ResponseWriter
	rc    *http.ResponseController
	// epoch and cursor are the position up to which the consumer has everything.
	epoch  string
	cursor uint64
}

func (s *invalidationStream) run(ctx context.Context) error {
	// Watch before the first read: a change committed in between is then either
	// in what is read or announced.
	wake, cancel := s.store.WatchAuthzInvalidations()
	defer cancel()

	// The timeouts of the server are for whole requests.
	_ = s.rc.SetReadDeadline(time.Time{}) // not supported by test recorders
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "private, no-store")
	if err := s.write(": connected\n\n"); err != nil {
		return err
	}

	tick := time.NewTicker(s.check)
	defer tick.Stop()
	for {
		if err := s.sendNew(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.end:
			return nil
		case <-wake:
		case <-tick.C:
			if err := s.stillAllowed(ctx); err != nil {
				return err
			}
			if err := s.write(": keepalive\n\n"); err != nil {
				return err
			}
		}
	}
}

// stillAllowed fails when the caller lost its credentials or its capability.
func (s *invalidationStream) stillAllowed(ctx context.Context) error {
	if err := hiveauth.Reauthenticate(ctx); err != nil {
		return fmt.Errorf("authenticate again: %w", err)
	}
	return s.authz.authorizeStream(ctx)
}

// sendNew sends everything committed after the cursor, in order. If that is not
// possible, it sends a GAP and goes on after the latest event.
func (s *invalidationStream) sendNew(ctx context.Context) error {
	for {
		page, err := s.store.ReadAuthzInvalidations(ctx, s.cursor, invalidationPageSize)
		if err != nil {
			return err
		}
		gap := page.Epoch != s.epoch || s.cursor < page.DroppedThrough || s.cursor > page.LastSeq
		if !gap && len(page.Events) == 0 {
			return nil
		}
		// What changed may be the right of this caller.
		if err := s.stillAllowed(ctx); err != nil {
			return err
		}
		if gap {
			s.epoch, s.cursor = page.Epoch, page.LastSeq
			if err := s.send(&hivev1.AuthzInvalidationEvent{
				Epoch: s.epoch, OccurredAt: timestamppb.Now(), HighWaterSeq: page.LastSeq,
				Kind: hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_GAP,
			}); err != nil {
				return err
			}
			continue
		}
		for _, e := range page.Events {
			if err := s.send(authzInvalidationProto(s.epoch, e)); err != nil {
				return err
			}
			s.cursor = e.Seq
		}
	}
}

func (s *invalidationStream) send(e *hivev1.AuthzInvalidationEvent) error {
	raw, err := wire.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode authz invalidation: %w", err)
	}
	return s.write("data: " + string(raw) + "\n\n")
}

func (s *invalidationStream) write(text string) error {
	_ = s.rc.SetWriteDeadline(time.Now().Add(streamWriteTime)) // not supported by test recorders
	if _, err := s.w.Write([]byte(text)); err != nil {
		return err
	}
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

func authzInvalidationProto(epoch string, e domain.AuthzInvalidation) *hivev1.AuthzInvalidationEvent {
	out := &hivev1.AuthzInvalidationEvent{
		Epoch: epoch, Seq: e.Seq, OccurredAt: timestamppb.New(e.OccurredAt),
		Owner: e.Device.Owner, DeviceKind: e.Device.Kind, DeviceSerial: e.Device.Serial, AgentId: e.AgentID, TeamId: e.TeamID,
	}
	switch e.Kind {
	case domain.InvalidateDeviceGrant:
		out.Kind = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_DEVICE_GRANT
	case domain.InvalidateAgentAccess:
		out.Kind = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_AGENT_ACCESS
	case domain.InvalidateTeamMembership:
		out.Kind = hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_TEAM_MEMBERSHIP
	default:
		// Also for a kind of a newer Hive on the same database: check everything.
		out = &hivev1.AuthzInvalidationEvent{Epoch: epoch, Seq: e.Seq, OccurredAt: out.OccurredAt,
			Kind: hivev1.AuthzInvalidationKind_AUTHZ_INVALIDATION_KIND_POLICY}
	}
	return out
}
