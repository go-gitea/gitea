// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package composer

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	composer_module "gitea.dev/modules/packages/composer"
	"gitea.dev/services/context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteDeterministicJSONPackageMetadata(t *testing.T) {
	resp := &PackageMetadataResponse{
		Minified: "composer/2.0",
		Packages: map[string][]*PackageVersionMetadata{
			"vendor/package": {
				{
					Name:    "vendor/package",
					Version: "1.0.0",
					Type:    "library",
					Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
					Metadata: &composer_module.Metadata{
						Require: map[string]string{
							"php":         ">=8.2",
							"ext-json":    "*",
							"psr/log":     "^3.0",
							"symfony/cli": "^7.0",
						},
						Extra: map[string]any{
							"supportLink":            "https://example.com/support",
							"description":            "example",
							"shopware-plugin-class":  "ExamplePlugin",
							"label":                  "Example",
							"manufacturerLink":       "https://example.com",
							"patches": map[string]any{
								"z-last":  "https://example.com/z.patch",
								"a-first": "https://example.com/a.patch",
							},
						},
					},
				},
			},
		},
	}

	render := func() string {
		rec := httptest.NewRecorder()
		ctx := &context.Context{
			Base: &context.Base{
				Resp: context.WrapResponseWriter(rec),
			},
		}
		writeDeterministicJSON(ctx, http.StatusOK, resp)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/json;charset=utf-8", rec.Header().Get("Content-Type"))
		return rec.Body.String()
	}

	first := render()
	for range 10 {
		assert.Equal(t, first, render())
	}
	assert.Contains(t, first, `"extra":{"description":"example","label":"Example","manufacturerLink":"https://example.com","patches":{"a-first":"https://example.com/a.patch","z-last":"https://example.com/z.patch"},"shopware-plugin-class":"ExamplePlugin","supportLink":"https://example.com/support"}`)
}
