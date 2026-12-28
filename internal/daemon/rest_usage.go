// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"fmt"
	"net/http"

	commonv1 "github.com/Work-Fort/Proto/gen/go/workfort/common/v1"
	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"
	"github.com/Work-Fort/Proto/wire"
	"github.com/danielgtaylor/huma/v2"

	"github.com/Work-Fort/Hive/internal/domain"
)

// usageSnapshotBody is a workfort.hive.v1 GetHiveUsageSnapshotResponse.
type usageSnapshotBody struct {
	protoBody[hivev1.GetHiveUsageSnapshotResponse, *hivev1.GetHiveUsageSnapshotResponse]
}

func (b usageSnapshotBody) MarshalJSON() ([]byte, error) { return wire.Marshal(b.Message()) }

type UsageSnapshotOutput struct {
	Body usageSnapshotBody
}

// smallCountBuckets are the wire values of the domain's buckets.
var smallCountBuckets = map[domain.SmallCountBucket]commonv1.SmallCountBucket{
	domain.SmallCountZero:          commonv1.SmallCountBucket_SMALL_COUNT_BUCKET_ZERO,
	domain.SmallCountOneToFive:     commonv1.SmallCountBucket_SMALL_COUNT_BUCKET_ONE_TO_FIVE,
	domain.SmallCountSixToTwenty:   commonv1.SmallCountBucket_SMALL_COUNT_BUCKET_SIX_TO_TWENTY,
	domain.SmallCountTwentyOnePlus: commonv1.SmallCountBucket_SMALL_COUNT_BUCKET_TWENTY_ONE_PLUS,
}

func registerUsageRoutes(api huma.API, store domain.UsageStore, authz *AuthzService) {
	huma.Register(api, huma.Operation{
		OperationID: "get-usage-snapshot",
		Method:      http.MethodGet,
		Path:        "/v1/usage/snapshot",
		Summary:     "Get how much Hive is used, as ranges",
		Description: "The range of the number of configured agents, also disabled ones and ones without a team. " +
			"Never returns IDs, names or exact counts. Requires a global usage:read.",
		Tags: []string{"Usage"},
	}, func(ctx context.Context, _ *struct{}) (*UsageSnapshotOutput, error) {
		if err := authz.AuthorizeREST(ctx, "usage:read", ""); err != nil {
			return nil, mapDomainErr(err)
		}
		n, err := store.CountAgents(ctx)
		if err != nil {
			return nil, mapDomainErr(err)
		}
		bucket, ok := smallCountBuckets[domain.SmallCountBucketOf(n)]
		if !ok {
			return nil, mapDomainErr(fmt.Errorf("no wire value for the bucket of the agent count"))
		}
		out := &UsageSnapshotOutput{}
		out.Body.Msg = &hivev1.GetHiveUsageSnapshotResponse{ConfiguredAgents: bucket}
		return out, nil
	})
}
