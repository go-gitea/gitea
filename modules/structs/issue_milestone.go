// Copyright 2016 The Gogs Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

import (
	"time"

	"gitea.dev/modules/optional"
)

// Milestone is a collection of issues on one repository
type Milestone struct {
	// ID is the unique identifier for the milestone
	ID int64 `json:"id"`
	// Title is the title of the milestone
	Title string `json:"title"`
	// Description provides details about the milestone
	Description string `json:"description"`
	// State indicates if the milestone is open or closed
	State StateType `json:"state"`
	// OpenIssues is the number of open issues in this milestone
	OpenIssues int `json:"open_issues"`
	// ClosedIssues is the number of closed issues in this milestone
	ClosedIssues int `json:"closed_issues"`
	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
	// swagger:strfmt date-time
	Updated *time.Time `json:"updated_at"`
	// swagger:strfmt date-time
	Closed *time.Time `json:"closed_at"`
	// swagger:strfmt date-time
	Deadline *time.Time `json:"due_on"`
}

// CreateMilestoneOption options for creating a milestone
type CreateMilestoneOption struct {
	// Title is the title of the new milestone
	// required: true
	Title string `json:"title" binding:"TrimSpace;Required"`
	// Description provides details about the milestone
	Description string `json:"description"`
	// swagger:strfmt date-time
	// Deadline is the due date for the milestone
	Deadline optional.Option[*string] `json:"due_on,omitzero"`
	// enum: ["open","closed"]
	// State indicates the initial state of the milestone
	State string `json:"state" binding:"In(open,closed)"`
}

// EditMilestoneOption options for editing a milestone
type EditMilestoneOption struct {
	// Title is the updated title of the milestone
	Title string `json:"title" binding:"TrimSpace"`
	// Description provides updated details about the milestone
	Description *string `json:"description"`
	// State indicates the updated state of the milestone
	// enum: ["open","closed"]
	State *string `json:"state" binding:"In(open,closed)"`
	// Deadline is the due date for the milestone, use null or empty string to remove the deadline
	// swagger:strfmt date-time
	Deadline optional.Option[*string] `json:"due_on,omitzero"`
}
