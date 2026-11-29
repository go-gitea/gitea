// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cvss

import (
	"os"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	result, err := Parse("CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H")
	require.NoError(t, err)
	assert.Equal(t, Result{Version: Version31, Vector: "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H", Score: 9.8, Rating: "critical"}, *result)

	result, err = Parse(" CVSS:4.0/AV:L/AC:L/AT:N/PR:L/UI:P/VC:N/VI:H/VA:H/SC:N/SI:L/SA:L ")
	require.NoError(t, err)
	assert.Equal(t, Result{Version: Version40, Vector: "CVSS:4.0/AV:L/AC:L/AT:N/PR:L/UI:P/VC:N/VI:H/VA:H/SC:N/SI:L/SA:L", Score: 5.2, Rating: "medium"}, *result)

	for _, vector := range []string{
		"",
		"CVSS:3.0/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
		"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H",
		"CVSS:4.0/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",
	} {
		_, err := Parse(vector)
		assert.ErrorIs(t, err, util.ErrInvalidArgument, vector)
	}
}

func TestBaseMetricsLocale(t *testing.T) {
	data, err := os.ReadFile("../../options/locale/locale_en-US.json")
	require.NoError(t, err)
	var locale map[string]string
	require.NoError(t, json.Unmarshal(data, &locale))
	for _, version := range []Version{Version31, Version40} {
		require.NotEmpty(t, BaseMetrics(version))
		for _, metric := range BaseMetrics(version) {
			assert.NotEmpty(t, locale[metric.NameKey], metric.NameKey)
			for _, value := range metric.Values {
				assert.NotEmpty(t, locale[value.NameKey], value.NameKey)
			}
		}
	}
}
