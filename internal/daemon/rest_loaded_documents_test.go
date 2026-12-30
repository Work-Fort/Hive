// SPDX-License-Identifier: Apache-2.0
package daemon

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	hiveauth "github.com/Work-Fort/Hive/internal/auth"
	"github.com/Work-Fort/Hive/internal/domain"
)

func TestREST_LoadedDocuments(t *testing.T) {
	forEachTestStore(t, func(t *testing.T, store domain.Store) {
		e := newDBPolicyEnvOn(t, store, []string{"root-admin"})
		e.grant(e.agentA.ID, "team-a", "role:read", "memory:read")
		e.grant("dave", "team-a", "role:read", "memory:read", "agent:manage", "team:read")
		e.tokens["dave-tok"] = hiveauth.Identity{Subject: "sub-dave", Username: "dave", AuthMethod: "oidc"}
		agent := e.agentA.ID

		teamDoc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/teams/"+e.teamA.ID+"/memory", "root-tok", map[string]any{"title": "Team one", "content": "c1"})).ID
		orgDoc := decode[documentResponse](t, e.expect(http.StatusCreated, http.MethodPost, "/v1/org/memory", "root-tok", map[string]any{"title": "Org one", "content": "o1"})).ID
		path := "/v1/agents/" + agent + "/loaded-documents"
		provision := func() {
			e.expect(http.StatusOK, http.MethodGet, "/v1/agents/me/provisioning", "agent-tok", nil)
		}
		get := func(tok string, at time.Time) loadedDocumentsResponse {
			p := path
			if !at.IsZero() {
				p += "?at=" + url.QueryEscape(at.Format(time.RFC3339Nano))
			}
			return decode[loadedDocumentsResponse](t, e.expect(http.StatusOK, http.MethodGet, p, tok, nil))
		}

		// Nothing was served yet, and someone else looking at the agent's
		// provisioning does not count as the agent loading it.
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+agent+"/provisioning", "root-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, path, "root-tok", nil)

		provision()
		first := get("root-tok", time.Time{})
		if len(first.Documents) != 2 || first.Hidden != 0 {
			t.Fatalf("first set = %+v", first)
		}
		byID := map[string]LoadedDocumentResponse{}
		for _, d := range first.Documents {
			byID[d.DocumentID] = d
		}
		if d := byID[teamDoc]; d.Number != 1 || d.Title != "Team one" || !d.HasContent || d.Kind != "team_memory" {
			t.Errorf("team doc = %+v", d)
		}

		// Provisioning again without a change records nothing new.
		time.Sleep(10 * time.Millisecond)
		provision()
		if again := get("root-tok", time.Time{}); !again.RecordedAt.Equal(first.RecordedAt) {
			t.Errorf("same set recorded again: %v vs %v", again.RecordedAt, first.RecordedAt)
		}

		// A change gives a new set; the old one still answers for earlier times.
		time.Sleep(10 * time.Millisecond)
		e.expect(http.StatusOK, http.MethodPut, "/v1/documents/"+teamDoc, "root-tok", map[string]any{"title": "Team two", "content": "c2"})
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+agent+"/provisioning", "root-tok", nil)
		if seen := get("root-tok", time.Time{}); !seen.RecordedAt.Equal(first.RecordedAt) {
			t.Errorf("a look by someone else was recorded: %+v", seen)
		}
		// The agent's own call by ID counts like /me.
		e.expect(http.StatusOK, http.MethodGet, "/v1/agents/"+agent+"/provisioning", "agent-tok", nil)
		second := get("root-tok", time.Time{})
		if !second.RecordedAt.After(first.RecordedAt) {
			t.Fatalf("no new set: %v vs %v", second.RecordedAt, first.RecordedAt)
		}
		for _, d := range second.Documents {
			if d.DocumentID == teamDoc && (d.Number != 2 || d.Title != "Team two") {
				t.Errorf("second team doc = %+v", d)
			}
		}
		old := get("root-tok", first.RecordedAt.Add(time.Millisecond))
		if !old.RecordedAt.Equal(first.RecordedAt) {
			t.Errorf("at the first set: %+v", old)
		}
		e.expect(http.StatusNotFound, http.MethodGet, path+"?at="+url.QueryEscape(first.RecordedAt.Add(-time.Second).Format(time.RFC3339Nano)), "root-tok", nil)

		// A purge keeps the record, but the title goes.
		e.expect(http.StatusOK, http.MethodPost, "/v1/document-revisions/purge", "root-tok",
			map[string]any{"target": map[string]any{"document": teamDoc}, "revisions": []int{1}})
		old = get("root-tok", first.RecordedAt.Add(time.Millisecond))
		for _, d := range old.Documents {
			if d.DocumentID == teamDoc && (d.HasContent || d.Title != "" || d.Number != 1) {
				t.Errorf("purged version = %+v", d)
			}
		}

		// Organization memory is left out without a count for who may not read it.
		if code, _ := e.do(http.MethodGet, "/v1/documents/"+orgDoc, "dave-tok", nil); code != http.StatusOK {
			dave := get("dave-tok", time.Time{})
			if dave.Hidden != 0 || len(dave.Documents) != 1 || dave.Documents[0].DocumentID != teamDoc {
				t.Errorf("dave = %+v", dave)
			}
		}

		// Without permission to read the agent's provisioning.
		e.expect(http.StatusForbidden, http.MethodGet, path, "reader-tok", nil)
		e.expect(http.StatusNotFound, http.MethodGet, "/v1/agents/nobody/loaded-documents", "root-tok", nil)
	})
}
