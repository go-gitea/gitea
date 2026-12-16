// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"net/http"

	"gitea.dev/modules/log"
	"gitea.dev/services/namespace"

	"github.com/go-chi/chi/v5"
)

// NamespacePreRoute rewrites paths through organization groups to the flat routes, before session and auth.
// It never responds by itself: hidden groups and stale paths are handled after the permission checks.
func NamespacePreRoute(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rctx := chi.RouteContext(r.Context())
		rewritten, match, err := namespace.ResolvePath(r.Context(), rctx.RoutePath)
		if err != nil {
			log.Error("ResolvePath %q: %v", rctx.RoutePath, err)
		} else if match != nil {
			rctx.RoutePath = rewritten
			r = r.WithContext(namespace.WithMatch(r.Context(), match))
		}
		next.ServeHTTP(w, r)
	})
}
