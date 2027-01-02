// Copyright 2016 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

import (
	"time"
)

// Release represents a repository release
type Release struct {
	// The unique identifier of the release
	ID int64 `json:"id"`
	// The name of the git tag associated with the release
	TagName string `json:"tag_name"`
	// The target commitish for the release
	Target string `json:"target_commitish"`
	// The display title of the release
	Title string `json:"name"`
	// The release notes or description
	Note string `json:"body"`
	// The API URL of the release
	URL string `json:"url"`
	// The HTML URL to view the release
	HTMLURL string `json:"html_url"`
	// The URL to download the tarball archive
	TarURL string `json:"tarball_url"`
	// The URL to download the zip archive
	ZipURL string `json:"zipball_url"`
	// The URL template for uploading release assets
	UploadURL string `json:"upload_url"`
	// Whether the release is a draft
	IsDraft bool `json:"draft"`
	// Whether the release is a prerelease
	IsPrerelease bool `json:"prerelease"`
	// Whether the tag, target and assets are locked
	IsImmutable bool `json:"immutable"`
	// swagger:strfmt date-time
	CreatedAt time.Time `json:"created_at"`
	// swagger:strfmt date-time
	PublishedAt *time.Time `json:"published_at"`
	// The user who published the release
	Publisher *User `json:"author"`
	// The files attached to the release
	Attachments []*Attachment `json:"assets"`
}

// swagger:enum MakeLatest
type MakeLatest string

const (
	MakeLatestTrue   MakeLatest = "true"
	MakeLatestFalse  MakeLatest = "false"
	MakeLatestLegacy MakeLatest = "legacy"
)

// CreateReleaseOption options when creating a release
type CreateReleaseOption struct {
	// required: true
	TagName string `json:"tag_name" binding:"Required"`
	// The message for the git tag
	TagMessage string `json:"tag_message"`
	// The target commitish for the release
	Target string `json:"target_commitish"`
	// The display title of the release
	Title string `json:"name"`
	// The release notes or description
	Note string `json:"body"`
	// Whether to create the release as a draft
	IsDraft bool `json:"draft"`
	// Whether to mark the release as a prerelease
	IsPrerelease bool `json:"prerelease"`
	// Whether to automatically generate release notes for the release
	GenerateNotes bool `json:"generate_release_notes"`
	// The previous tag to use as the starting point of the generated release notes
	PreviousTagName string `json:"previous_tag_name"`
}

// GenerateReleaseNotesOption options when generating release notes
type GenerateReleaseNotesOption struct {
	// The name of the tag to generate release notes for
	// required: true
	TagName string `json:"tag_name" binding:"Required"`
	// The branch or commitish the release targets when tag_name does not exist yet
	TargetCommitish string `json:"target_commitish"`
	// The previous tag to use as the starting point of the changelog range
	PreviousTagName string `json:"previous_tag_name"`
}

// ReleaseNotes contains generated release notes content
type ReleaseNotes struct {
	// The suggested name of the release
	Name string `json:"name"`
	// The generated release notes body
	Body string `json:"body"`
	// "true" sets the release as the latest, "false" keeps the current latest, "legacy" returns to the newest stable release by date. If omitted, a newly published release becomes the latest only if it is the newest by date
	MakeLatest MakeLatest `json:"make_latest" binding:"In(,true,false,legacy)"`
}

// EditReleaseOption options when editing a release
type EditReleaseOption struct {
	// The new name of the git tag
	TagName string `json:"tag_name"`
	// The new target commitish for the release
	Target string `json:"target_commitish"`
	// The new display title of the release
	Title string `json:"name"`
	// The new release notes or description
	Note string `json:"body"`
	// Whether to change the draft status
	IsDraft *bool `json:"draft"`
	// Whether to change the prerelease status
	IsPrerelease *bool `json:"prerelease"`
	// "true" sets the release as the latest, "false" keeps the current latest, "legacy" returns to the newest stable release by date. If omitted, a newly published release becomes the latest only if it is the newest by date
	MakeLatest MakeLatest `json:"make_latest" binding:"In(,true,false,legacy)"`
}
