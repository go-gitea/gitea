// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/json"
	api "gitea.dev/modules/structs"
	webhook_module "gitea.dev/modules/webhook"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPackagistJSONPayload(t *testing.T) {
	for _, testCase := range []struct {
		event   webhook_module.HookEventType
		payload func() api.Payloader
	}{
		{webhook_module.HookEventPush, func() api.Payloader { return pushTestPayload() }},
		{webhook_module.HookEventCreate, func() api.Payloader { return createTestPayload() }},
	} {
		t.Run(string(testCase.event), func(t *testing.T) {
			data, err := testCase.payload().JSONPayload()
			require.NoError(t, err)

			hook := &webhook_model.Webhook{
				RepoID:     3,
				IsActive:   true,
				Type:       webhook_module.PACKAGIST,
				URL:        "https://packagist.org/api/update-package?username=THEUSERNAME&apiToken=TOPSECRETAPITOKEN",
				Meta:       `{"package_url":"https://packagist.org/packages/example"}`,
				HTTPMethod: "POST",
			}
			task := &webhook_model.HookTask{
				HookID:         hook.ID,
				EventType:      testCase.event,
				PayloadContent: string(data),
				PayloadVersion: 2,
			}

			req, reqBody, err := newPackagistRequest(t.Context(), hook, task)
			require.NotNil(t, req)
			require.NotNil(t, reqBody)
			require.NoError(t, err)

			assert.Equal(t, "POST", req.Method)
			assert.Equal(t, "https://packagist.org/api/update-package?username=THEUSERNAME&apiToken=TOPSECRETAPITOKEN", req.URL.String())
			assert.Equal(t, "sha256=", req.Header.Get("X-Hub-Signature-256"))
			assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
			var body PackagistPayload
			err = json.NewDecoder(req.Body).Decode(&body)
			assert.NoError(t, err)
			if testCase.event == webhook_module.HookEventPush {
				assert.Equal(t, "https://packagist.org/packages/example", body.PackagistRepository.URL)
			} else {
				assert.Empty(t, body.PackagistRepository.URL)
			}
		})
	}
}
