// SPDX-License-Identifier: Apache-2.0
package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_GetPrincipalDirectory(t *testing.T) {
	var lastQuery, lastINM string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/directory/principals" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		lastQuery, lastINM = r.URL.RawQuery, r.Header.Get("If-None-Match")
		if lastINM == `"e1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"e1"`)
		_, _ = w.Write([]byte(`{"etag":"e1","principals":[
			{"kind":"user","principal":"sub-a","username":"alice","display_name":"Alice","teams":["eng"],"is_lead":false},
			{"kind":"agent","principal":"dev","username":"dev","display_name":"Dev","teams":[],"team_id":"tm_1","is_lead":true}]}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "tok")
	ctx := context.Background()

	d, err := c.GetPrincipalDirectory(ctx, PrincipalDirectoryOptions{})
	if err != nil || d.ETag != "e1" || len(d.Principals) != 2 || lastQuery != "" || lastINM != "" {
		t.Fatalf("get = %+v, %v (query %q, inm %q)", d, err, lastQuery, lastINM)
	}
	if u := d.Principals[0]; u.Kind != "user" || u.DisplayName != "Alice" || len(u.Teams) != 1 || u.TeamID != "" {
		t.Errorf("user = %+v", u)
	}
	if a := d.Principals[1]; !a.IsLead || a.TeamID != "tm_1" || a.Teams == nil {
		t.Errorf("agent = %+v", a)
	}

	if _, err := c.GetPrincipalDirectory(ctx, PrincipalDirectoryOptions{Kind: "agent", Query: "de v"}); err != nil {
		t.Fatal(err)
	}
	if lastQuery != "kind=agent&q=de+v" {
		t.Errorf("query = %q", lastQuery)
	}

	d, err = c.GetPrincipalDirectory(ctx, PrincipalDirectoryOptions{ETag: "e1"})
	if !errors.Is(err, ErrNotModified) || d != nil {
		t.Errorf("conditional = %+v, %v", d, err)
	}
}
