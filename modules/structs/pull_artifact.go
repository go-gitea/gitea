// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

import "time"

// swagger:enum PullArtifactType
type PullArtifactType string

const (
	PullArtifactTypeGeneric      PullArtifactType = "generic" // Markdown
	PullArtifactTypeEmbeddedHTML PullArtifactType = "embedded_html"
)

// PullArtifact is a Markdown or HTML page attached to a pull request, such as screenshots or a test report
type PullArtifact struct {
	ID             int64            `json:"id"`
	Number         int64            `json:"number"`
	Name           string           `json:"name"`
	Type           PullArtifactType `json:"type"`
	Body           string           `json:"body"`
	Creator        *User            `json:"creator"`
	UpdatedByActor *User            `json:"updated_by_actor"`
	// the commit the shown version was made for, null when it is not tied to a commit
	CommitOID *string `json:"commit_oid"`
	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
	// swagger:strfmt date-time
	Updated time.Time `json:"updated_at"`
}

// PullArtifactVersion is one published version of a pull request artifact
type PullArtifactVersion struct {
	Version   int64   `json:"version"`
	Name      string  `json:"name"`
	Body      string  `json:"body"`
	CommitOID *string `json:"commit_oid"`
	Actor     *User   `json:"actor"`
	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
}

// PullArtifactWithVersions is a pull request artifact with its versions, newest first
type PullArtifactWithVersions struct {
	Artifact    *PullArtifact          `json:"artifact"`
	Versions    []*PullArtifactVersion `json:"versions"`
	HasNextPage bool                   `json:"has_next_page"`
}

// PutPullArtifactOption options for creating or replacing a pull request artifact
type PutPullArtifactOption struct {
	// generic (Markdown, the default) or embedded_html, cannot be changed after creation
	Type PullArtifactType `json:"type"`
	// Markdown, or HTML source for embedded_html
	// required: true
	Body *string `json:"body"`
	// full ID of the commit the artifact was made for
	CommitOID string `json:"commit_oid"`
}

// EditPullArtifactOption options for publishing a new version of a pull request artifact, omitted fields keep their values
type EditPullArtifactOption struct {
	Body      *string `json:"body"`
	CommitOID *string `json:"commit_oid"`
}
