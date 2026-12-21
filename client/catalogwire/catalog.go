// SPDX-License-Identifier: Apache-2.0
// Package catalogwire adapts generated messages to Hive's numeric REST JSON.
package catalogwire

import (
	"time"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Request keeps the required models array even for an empty partial report.
type Request struct {
	*hivev1.PutCatalogModelsRequest
	Models []*hivev1.DiscoveredModel `json:"models"`
}

// Response shadows omitempty fields required even for a zero-result list.
type Response struct {
	*hivev1.CatalogModelsResponse
	Added  int32   `json:"added"`
	Models []Model `json:"models"`
}

// Model shadows only timestamps: encoding/json would otherwise emit seconds
// and nanos objects, while ProtoJSON would stringify the token counts.
type Model struct {
	*hivev1.CatalogModel
	DiscoveredAt     *time.Time `json:"discovered_at,omitempty"`
	LastSeenAt       *time.Time `json:"last_seen_at,omitempty"`
	UnavailableSince *time.Time `json:"unavailable_since,omitempty"`
}

func timestamp(t *timestamppb.Timestamp) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.AsTime())
}

func NewResponse(r *hivev1.CatalogModelsResponse) Response {
	out := Response{CatalogModelsResponse: r, Added: r.Added, Models: make([]Model, len(r.Models))}
	for i, m := range r.Models {
		out.Models[i] = Model{m, timestamp(m.DiscoveredAt), timestamp(m.LastSeenAt), timestamp(m.UnavailableSince)}
	}
	return out
}
