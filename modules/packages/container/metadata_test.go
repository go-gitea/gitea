// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package container

import (
	"fmt"
	"strings"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/packages"
	"gitea.dev/modules/packages/container/helm"

	oci "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseImageConfig(t *testing.T) {
	description := "Image Description"
	author := "Gitea"
	license := "MIT"
	projectURL := "https://gitea.com"
	repositoryURL := "https://gitea.com/gitea"
	documentationURL := "https://docs.gitea.com"

	// FIXME: JSON-KEY-CASE: the test case is not right, the config fields are capitalized in the spec
	// https://github.com/opencontainers/image-spec/blob/main/schema/config-schema.json
	configOCI := `{"config": {"labels": {"` + labelAuthors + `": "` + author + `", "` + labelLicenses + `": "` + license + `", "` + labelURL + `": "` + projectURL + `", "` + labelSource + `": "` + repositoryURL + `", "` + labelDocumentation + `": "` + documentationURL + `", "` + labelDescription + `": "` + description + `"}}, "history": [{"created_by": "do it 1"}, {"created_by": "dummy #(nop) do it 2"}]}`

	metadata, err := ParseImageConfig(oci.MediaTypeImageManifest, strings.NewReader(configOCI))
	assert.NoError(t, err)

	assert.Equal(t, TypeOCI, metadata.Type)
	assert.Equal(t, description, metadata.Description)
	assert.ElementsMatch(t, []string{author}, metadata.Authors)
	assert.Equal(t, license, metadata.Licenses)
	assert.Equal(t, projectURL, metadata.ProjectURL)
	assert.Equal(t, repositoryURL, metadata.RepositoryURL)
	assert.Equal(t, documentationURL, metadata.DocumentationURL)
	assert.ElementsMatch(t, []string{"do it 1", "do it 2"}, metadata.ImageLayers)
	assert.Equal(
		t,
		map[string]string{
			labelAuthors:       author,
			labelLicenses:      license,
			labelURL:           projectURL,
			labelSource:        repositoryURL,
			labelDocumentation: documentationURL,
			labelDescription:   description,
		},
		metadata.Labels,
	)
	assert.Empty(t, metadata.Manifests)

	configHelm := `{"description":"` + description + `", "home": "` + projectURL + `", "sources": ["` + repositoryURL + `"], "maintainers":[{"name":"` + author + `"}]}`

	metadata, err = ParseImageConfig(helm.ConfigMediaType, strings.NewReader(configHelm))
	assert.NoError(t, err)

	assert.Equal(t, TypeHelm, metadata.Type)
	assert.Equal(t, description, metadata.Description)
	assert.ElementsMatch(t, []string{author}, metadata.Authors)
	assert.Equal(t, projectURL, metadata.ProjectURL)
	assert.Equal(t, repositoryURL, metadata.RepositoryURL)

	metadata, err = ParseImageConfig("anything-unknown", strings.NewReader(""))
	require.NoError(t, err)
	assert.Equal(t, &Metadata{Platform: "unknown/unknown"}, metadata)

	_, err = ParseImageConfig(oci.MediaTypeImageConfig, strings.NewReader(`{"history": [{"created_by": "`+strings.Repeat("a", maxImageConfigSize)+`"}]}`))
	assert.ErrorIs(t, err, packages.ErrContentTooLarge)

	_, err = ParseImageConfig(helm.ConfigMediaType, strings.NewReader(`{"keywords":[`+strings.Repeat(`"a",`, maxJSONElements)+`"a"]}`))
	assert.ErrorIs(t, err, json.ErrTooManyElements)

	members := make([]string, maxJSONElements+1)
	for i := range members {
		members[i] = fmt.Sprintf(`"%d/tcp":{}`, i)
	}
	exposedPorts := "{" + strings.Join(members, ",") + "}"
	_, err = ParseImageConfig(oci.MediaTypeImageManifest, strings.NewReader(`{"config":{"ExposedPorts":`+exposedPorts+`}}`))
	assert.NoError(t, err)
	_, err = ParseImageConfig(oci.MediaTypeImageConfig, strings.NewReader(`{"config":{"Labels":`+strings.ReplaceAll(exposedPorts, "{}", `""`)+`}}`))
	assert.ErrorIs(t, err, json.ErrTooManyElements)
}
