// SPDX-License-Identifier: GPL-3.0-or-later
package daemon

import (
	"net/http"
	"strings"
)

// publicPathSkip routes public paths (health, OpenAPI docs) to the unprotected
// handler, and all other paths through the auth middleware.
func publicPathSkip(protected http.Handler, unprotected http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/health",
			r.URL.Path == "/ui/health",
			strings.HasPrefix(r.URL.Path, "/ui/"),
			r.URL.Path == "/openapi",
			strings.HasPrefix(r.URL.Path, "/docs"):
			unprotected.ServeHTTP(w, r)
		default:
			protected.ServeHTTP(w, r)
		}
	})
}
