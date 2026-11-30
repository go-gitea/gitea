// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

import "time"

// SecurityReportState is the state of a security report, the closed states are the verdict
// swagger:enum SecurityReportState
type SecurityReportState string

const (
	SecurityReportStateNew           SecurityReportState = "new"
	SecurityReportStateNeedsMoreInfo SecurityReportState = "needs_more_info"
	SecurityReportStateTriaged       SecurityReportState = "triaged"
	SecurityReportStateResolved      SecurityReportState = "resolved"
	SecurityReportStateInformative   SecurityReportState = "informative"
	SecurityReportStateNotApplicable SecurityReportState = "not_applicable"
	SecurityReportStateDuplicate     SecurityReportState = "duplicate"
	SecurityReportStateSpam          SecurityReportState = "spam"
)

// SecurityReportSeverity is the optional severity of a security report
// swagger:enum SecurityReportSeverity
type SecurityReportSeverity string

const (
	SecurityReportSeverityLow      SecurityReportSeverity = "low"
	SecurityReportSeverityMedium   SecurityReportSeverity = "medium"
	SecurityReportSeverityHigh     SecurityReportSeverity = "high"
	SecurityReportSeverityCritical SecurityReportSeverity = "critical"
)

// SecurityReportActivityType is the type of a security report timeline entry
// swagger:enum SecurityReportActivityType
type SecurityReportActivityType string

const (
	SecurityReportActivityComment            SecurityReportActivityType = "comment"
	SecurityReportActivityStateChanged       SecurityReportActivityType = "state_changed"
	SecurityReportActivityTitleChanged       SecurityReportActivityType = "title_changed"
	SecurityReportActivitySeverityChanged    SecurityReportActivityType = "severity_changed"
	SecurityReportActivityLabelAdded         SecurityReportActivityType = "label_added"
	SecurityReportActivityLabelRemoved       SecurityReportActivityType = "label_removed"
	SecurityReportActivityGuestAdded         SecurityReportActivityType = "guest_added"
	SecurityReportActivityGuestRemoved       SecurityReportActivityType = "guest_removed"
	SecurityReportActivityDisclosed          SecurityReportActivityType = "disclosed"
	SecurityReportActivityUndisclosed        SecurityReportActivityType = "undisclosed"
	SecurityReportActivityAdvisoryURLChanged SecurityReportActivityType = "advisory_url_changed"
)

// SecurityReport is a private vulnerability report
type SecurityReport struct {
	UUID   string `json:"uuid"`
	Number int64  `json:"number"`
	Title  string `json:"title"`
	// the report as submitted, it never changes
	Content  string                 `json:"content"`
	State    SecurityReportState    `json:"state"`
	Severity SecurityReportSeverity `json:"severity,omitempty"`
	Reporter *User                  `json:"reporter"`
	// the reporter closed the report as not applicable
	ClosedByReporter bool                       `json:"closed_by_reporter"`
	DuplicateOf      *SecurityReportDuplicateOf `json:"duplicate_of,omitempty"`
	// link to the canonical advisory, wherever it is published
	AdvisoryURL string `json:"advisory_url,omitempty"`
	// only for triagers and not in lists
	Labels []*Label `json:"labels,omitempty"`
	// only for triagers and not in lists
	Guests  []*User `json:"guests,omitempty"`
	HTMLURL string  `json:"html_url"`
	URL     string  `json:"url"`
	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
	// swagger:strfmt date-time
	Updated time.Time `json:"updated_at"`
	// swagger:strfmt date-time
	Closed *time.Time `json:"closed_at"`
	// swagger:strfmt date-time
	Disclosed *time.Time `json:"disclosed_at"`
}

// SecurityReportDuplicateOf is the metadata of the original report, which the duplicate's reporter may not see otherwise
type SecurityReportDuplicateOf struct {
	Number int64               `json:"number"`
	State  SecurityReportState `json:"state"`
	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
}

// SecurityReportActivity is an entry of the append-only timeline of a security report
type SecurityReportActivity struct {
	ID     int64                      `json:"id"`
	Type   SecurityReportActivityType `json:"type"`
	Poster *User                      `json:"poster"`
	// internal comments are only visible to triagers
	Internal bool `json:"internal"`
	// the comment, only for comments
	Body     string `json:"body,omitempty"`
	OldValue string `json:"old_value,omitempty"`
	NewValue string `json:"new_value,omitempty"`
	// the original report when the state changed to duplicate
	DuplicateOf int64 `json:"duplicate_of,omitempty"`
	// the added or removed label
	Label *Label `json:"label,omitempty"`
	// the added or removed guest
	Guest *User `json:"guest,omitempty"`
	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
}

// CreateSecurityReportOption options to report a vulnerability
type CreateSecurityReportOption struct {
	// required: true
	Title string `json:"title" binding:"Required;MaxSize(255)"`
	// required: true
	Content  string                 `json:"content" binding:"Required"`
	Severity SecurityReportSeverity `json:"severity"`
}

// EditSecurityReportOption options to triage a security report, the reporter may only set the state to not_applicable
type EditSecurityReportOption struct {
	Title *string `json:"title"`
	// `low`, `medium`, `high` or `critical`, an empty string removes the severity
	Severity *string              `json:"severity"`
	State    *SecurityReportState `json:"state"`
	// number of the original report, required with the duplicate state
	DuplicateOf *int64 `json:"duplicate_of"`
	// an empty string removes the link
	AdvisoryURL *string `json:"advisory_url"`
}

// CreateSecurityReportCommentOption options to comment on a security report
type CreateSecurityReportCommentOption struct {
	// required: true
	Body string `json:"body" binding:"Required"`
	// only triagers can write internal comments
	Internal bool `json:"internal"`
}
