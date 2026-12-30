// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"testing"

	"github.com/Work-Fort/Proto/wire"

	hivev1 "github.com/Work-Fort/Proto/gen/go/workfort/hive/v1"

	"github.com/Work-Fort/Hive/internal/domain"
	"github.com/Work-Fort/Hive/internal/policy"
)

const historyPath = "/v1/directory/teams/history-checkpoint"

// The formulas of Proto team_directory.proto, written out again on purpose: the
// other services compute them too.
func historyGenesis(epoch string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("workfort-hive-team-history-v1:"+epoch+":0")))
}

func historyNext(prev string, seq int, teamID string) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s", prev, seq, teamID)))
}

func (e *dbPolicyEnv) readDirectory(token string) (*hivev1.TeamDirectory, map[string]any) {
	e.t.Helper()
	raw := e.expect(http.StatusOK, http.MethodGet, "/v1/directory/teams", token, nil)
	var dir hivev1.TeamDirectory
	if err := wire.Unmarshal(raw, &dir); err != nil {
		e.t.Fatalf("%v: %s", err, raw)
	}
	return &dir, jsonObject(e.t, raw)
}

func (e *dbPolicyEnv) checkpoint(token string, seq int) *hivev1.TeamCreationCheckpoint {
	e.t.Helper()
	raw := e.expect(http.StatusOK, http.MethodGet, fmt.Sprintf("%s?seq=%d", historyPath, seq), token, nil)
	var c hivev1.TeamCreationCheckpoint
	if err := wire.Unmarshal(raw, &c); err != nil {
		e.t.Fatalf("%v: %s", err, raw)
	}
	return &c
}

// expectCheckpoint checks the answer for seq against the directory read before.
func (e *dbPolicyEnv) expectCheckpoint(dir *hivev1.TeamDirectory, seq int, digest string) {
	e.t.Helper()
	c := e.checkpoint("root-tok", seq)
	if c.GetSeq() != uint64(seq) || c.GetHistoryDigest() != digest || c.GetDirectoryEpoch() != dir.GetDirectoryEpoch() ||
		c.GetTeamCreationWatermark() != dir.GetTeamCreationWatermark() || c.GetTeamCreationDigest() != dir.GetTeamCreationDigest() {
		e.t.Errorf("checkpoint %d = %v, want digest %s and the end of %v", seq, c, digest, dir)
	}
}

func TestTeamDirectoryGenesisWatermarkZero(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		// Not newDBPolicyEnv: that creates a team.
		prov, err := policy.NewDBProvider(context.Background(), store, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(prov.Close)
		health := NewHealthService()
		e := &dbPolicyEnv{t: t, store: store, srv: NewServer(ServerConfig{
			OIDCValidator:   mapTokenValidator{"root-tok": {Subject: "sub-root", Username: "root-admin", AuthMethod: "oidc"}},
			Policy:          prov,
			BootstrapAdmins: []string{"root-admin"},
			Health:          health,
			Store:           store,
			Provisioning:    NewProvisioningService(store, health, 10),
		})}

		dir, raw := e.readDirectory("root-tok")
		if raw["team_creation_watermark"] != "0" || dir.TeamCreationWatermark == nil || dir.GetTeamCreationWatermark() != 0 {
			t.Errorf("watermark = %v, want an explicit 0", raw["team_creation_watermark"])
		}
		if len(dir.GetDirectoryEpoch()) != 32 || dir.GetTeamCreationDigest() != historyGenesis(dir.GetDirectoryEpoch()) {
			t.Errorf("epoch %q, digest %q: want H_0", dir.GetDirectoryEpoch(), dir.GetTeamCreationDigest())
		}
		e.expectCheckpoint(dir, 0, dir.GetTeamCreationDigest())
		e.expect(http.StatusNotFound, http.MethodGet, historyPath+"?seq=1", "root-tok", nil)
	})
}

func TestTeamCreationHashChainAndSoftDeleteCheckpoint(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		ids := []string{e.teamA.ID}
		for _, name := range []string{"team-b", "team-c"} {
			created := jsonObject(t, e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", "root-tok", map[string]any{"name": name}))
			ids = append(ids, created["ID"].(string))
		}
		before, _ := e.readDirectory("root-tok")
		digests := []string{historyGenesis(before.GetDirectoryEpoch())}
		for i, id := range ids {
			digests = append(digests, historyNext(digests[i], i+1, id))
		}
		// Ordered by slug: team-a, team-b, team-c.
		for i, team := range before.GetTeams() {
			if team.GetId() != ids[i] || team.GetCreatedSeq() != uint64(i+1) || team.GetCreationHistoryDigest() != digests[i+1] {
				t.Errorf("team %d = %v, want digest %s", i+1, team, digests[i+1])
			}
		}
		if before.GetTeamCreationWatermark() != 3 || before.GetTeamCreationDigest() != digests[3] {
			t.Fatalf("directory = %v", before)
		}

		// Deleting the last team, a cutoff somebody may remember, changes nothing.
		e.expect(http.StatusNoContent, http.MethodDelete, "/v1/teams/"+ids[2], "root-tok", nil)
		after, _ := e.readDirectory("root-tok")
		if len(after.GetTeams()) != 2 || after.GetTeamCreationWatermark() != 3 || after.GetTeamCreationDigest() != digests[3] ||
			after.GetEtag() == before.GetEtag() {
			t.Fatalf("directory after the delete = %v", after)
		}
		e.expectCheckpoint(after, 3, digests[3])

		// The next team goes on after the deleted one.
		created := jsonObject(t, e.expect(http.StatusCreated, http.MethodPost, "/v1/teams", "root-tok", map[string]any{"name": "team-d"}))
		digests = append(digests, historyNext(digests[3], 4, created["ID"].(string)))
		tip, _ := e.readDirectory("root-tok")
		if tip.GetTeamCreationWatermark() != 4 || tip.GetTeamCreationDigest() != digests[4] {
			t.Fatalf("directory after the next create = %v", tip)
		}
		for seq, digest := range digests {
			e.expectCheckpoint(tip, seq, digest)
		}

		for query, want := range map[string]int{
			"?seq=5": http.StatusNotFound, "?seq=9223372036854775807": http.StatusNotFound,
			"": http.StatusBadRequest, "?seq=": http.StatusBadRequest, "?seq=-1": http.StatusBadRequest,
			"?seq=x": http.StatusBadRequest, "?seq=1.5": http.StatusBadRequest,
		} {
			e.expect(want, http.MethodGet, historyPath+query, "root-tok", nil)
		}
	})
}

func TestTeamHistoryCheckpointAuthz(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		// A bad or unknown number tells a caller without the right nothing.
		for _, query := range []string{"?seq=0", "?seq=1", "?seq=99", "?seq=x"} {
			e.expect(http.StatusForbidden, http.MethodGet, historyPath+query, "reader-tok", nil)
		}
		e.expect(http.StatusUnauthorized, http.MethodGet, historyPath+"?seq=0", "", nil)
		e.grant("rita", "*", "team:read")
		if c := e.checkpoint("reader-tok", 1); c.GetHistoryDigest() == "" || c.GetHistoryDigest() != c.GetTeamCreationDigest() {
			t.Errorf("checkpoint = %v", c)
		}
	})
}
