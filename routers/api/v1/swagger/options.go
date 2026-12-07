// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package swagger

import (
	api "gitea.dev/modules/structs"
	"gitea.dev/services/forms"
)

// not actually a set of parameters, just a hack to get go-swagger to include
// definitions of the various XYZOption structs. The annotation below uses an
// operation id that matches no route, so the spec carries no unused response
// or parameter for it while still emitting the referenced definitions.

// swagger:parameters parameterBodies
type swaggerParameterBodies struct {
	// in:body
	UpdatePullRequestViewedFilesOptions api.UpdatePullRequestViewedFilesOptions

	// in:body
	AddCollaboratorOption api.AddCollaboratorOption

	// in:body
	CreateEmailOption api.CreateEmailOption
	// in:body
	DeleteEmailOption api.DeleteEmailOption

	// in:body
	CreateHookOption api.CreateHookOption
	// in:body
	EditHookOption api.EditHookOption

	// in:body
	EditGitHookOption api.EditGitHookOption

	// in:body
	CreateIssueOption api.CreateIssueOption
	// in:body
	EditIssueOption api.EditIssueOption
	// in:body
	EditDeadlineOption api.EditDeadlineOption
	// in:body
	IssueAssigneesOption api.IssueAssigneesOption

	// in:body
	CreateIssueCommentOption api.CreateIssueCommentOption
	// in:body
	EditIssueCommentOption api.EditIssueCommentOption
	// in:body
	IssueMeta api.IssueMeta

	// in:body
	IssueLabelsOption api.IssueLabelsOption

	// in:body
	CreateKeyOption api.CreateKeyOption

	// in:body
	CreateDeployKeyTokenOption api.CreateDeployKeyTokenOption

	// in:body
	RenameUserOption api.RenameUserOption

	// in:body
	CreateLabelOption api.CreateLabelOption
	// in:body
	EditLabelOption api.EditLabelOption

	// in:body
	MarkupOption api.MarkupOption
	// in:body
	MarkdownOption api.MarkdownOption

	// in:body
	CreateMilestoneOption api.CreateMilestoneOption
	// in:body
	EditMilestoneOption api.EditMilestoneOption

	// in:body
	CreateOrgOption api.CreateOrgOption
	// in:body
	EditOrgOption api.EditOrgOption

	// in:body
	CreatePullRequestOption api.CreatePullRequestOption
	// in:body
	EditPullRequestOption api.EditPullRequestOption
	// in:body
	CreatePullRequestStackOption api.CreatePullRequestStackOption
	// in:body
	EditPullRequestStackOption api.EditPullRequestStackOption
	// in:body
	InsertPullRequestStackOption api.InsertPullRequestStackOption
	// in:body
	PullRequestStackRevisionOption api.PullRequestStackRevisionOption
	// in:body
	PullRequestStackOperationOption api.PullRequestStackOperationOption
	// in:body
	SynchronizePullRequestStackOption api.SynchronizePullRequestStackOption
	// in:body
	MergePullRequestOption forms.MergePullRequestForm

	// in:body
	AddToMergeQueueOption api.AddToMergeQueueOption

	// in:body
	SubmitMergeQueueLandingOption api.SubmitMergeQueueLandingOption

	// in:body
	CreateReleaseOption api.CreateReleaseOption
	// in:body
	EditReleaseOption api.EditReleaseOption

	// in:body
	CreateRepoOption api.CreateRepoOption
	// in:body
	EditRepoOption api.EditRepoOption
	// in:body
	RenameBranchRepoOption api.RenameBranchRepoOption
	// in:body
	TransferRepoOption api.TransferRepoOption
	// in:body
	CreateForkOption api.CreateForkOption
	// in:body
	GenerateRepoOption api.GenerateRepoOption

	// in:body
	CreateStatusOption api.CreateStatusOption

	// in:body
	CreateTeamOption api.CreateTeamOption
	// in:body
	EditTeamOption api.EditTeamOption

	// in:body
	AddTimeOption api.AddTimeOption

	// in:body
	CreateUserOption api.CreateUserOption

	// in:body
	EditUserOption api.EditUserOption

	// in:body
	EditAttachmentOptions api.EditAttachmentOptions

	// in:body
	GetFilesOptions api.GetFilesOptions

	// in:body
	ApplyDiffPatchFileOptions api.ApplyDiffPatchFileOptions

	// in:body
	ChangeFilesOptions api.ChangeFilesOptions

	// in:body
	CreateFileOptions api.CreateFileOptions

	// in:body
	UpdateFileOptions api.UpdateFileOptions

	// in:body
	DeleteFileOptions api.DeleteFileOptions

	// in:body
	CommitDateOptions api.CommitDateOptions

	// in:body
	RepoTopicOptions api.RepoTopicOptions

	// in:body
	EditReactionOption api.EditReactionOption

	// in:body
	EditPullReviewOption api.EditPullReviewOption

	// in:body
	CreateBranchRepoOption api.CreateBranchRepoOption
	// in:body
	UpdateBranchRepoOption api.UpdateBranchRepoOption

	// in:body
	CreateBranchProtectionOption api.CreateBranchProtectionOption

	// in:body
	EditBranchProtectionOption api.EditBranchProtectionOption

	// in:body
	UpdateBranchProtectionPriories api.UpdateBranchProtectionPriories

	// in:body
	CreateOAuth2ApplicationOptions api.CreateOAuth2ApplicationOptions

	// in:body
	CreatePullReviewOptions api.CreatePullReviewOptions

	// in:body
	CreatePullReviewComment api.CreatePullReviewComment

	// in:body
	CreatePullReviewCommentReplyOptions api.CreatePullReviewCommentReplyOptions

	// in:body
	SubmitPullReviewOptions api.SubmitPullReviewOptions

	// in:body
	UpdatePullReviewOptions api.UpdatePullReviewOptions

	// in:body
	DismissPullReviewOptions api.DismissPullReviewOptions

	// in:body
	MigrateRepoOptions api.MigrateRepoOptions

	// in:body
	PullReviewRequestOptions api.PullReviewRequestOptions

	// in:body
	CreateTagOption api.CreateTagOption

	// in:body
	CreateTagProtectionOption api.CreateTagProtectionOption

	// in:body
	EditTagProtectionOption api.EditTagProtectionOption

	// in:body
	CreateAccessTokenOption api.CreateAccessTokenOption

	// in:body
	UserSettingsOptions api.UserSettingsOptions

	// in:body
	CreateWikiPageOptions api.CreateWikiPageOptions

	// in:body
	CreatePushMirrorOption api.CreatePushMirrorOption

	// in:body
	UpdateUserAvatarOptions api.UpdateUserAvatarOption

	// in:body
	UpdateRepoAvatarOptions api.UpdateRepoAvatarOption

	// in:body
	CreateOrUpdateSecretOption api.CreateOrUpdateSecretOption

	// in:body
	UserBadgeOption api.UserBadgeOption

	// in:body
	CreateVariableOption api.CreateVariableOption

	// in:body
	RenameOrgOption api.RenameOrgOption

	// in:body
	CreateActionWorkflowDispatch api.CreateActionWorkflowDispatch

	// in:body
	UpdateVariableOption api.UpdateVariableOption

	// in:body
	EditActionRunnerOption api.EditActionRunnerOption

	// in:body
	LockIssueOption api.LockIssueOption

	// in:body
	CreateProjectOption api.CreateProjectOption
	// in:body
	EditProjectOption api.EditProjectOption

	// in:body
	CreateProjectColumnOption api.CreateProjectColumnOption
	// in:body
	EditProjectColumnOption api.EditProjectColumnOption

	// in:body
	MoveProjectColumnsOption api.MoveProjectColumnsOption

	// in:body
	MoveProjectIssueOption api.MoveProjectIssueOption

	// in:body
	CreateProjectWorkflowOption api.CreateProjectWorkflowOption

	// in:body
	EditProjectWorkflowOption api.EditProjectWorkflowOption

	// in:body
	MergeUpstreamRequest api.MergeUpstreamRequest
}
