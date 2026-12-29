// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	project_model "gitea.dev/models/project"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	issue_indexer "gitea.dev/modules/indexer/issues"
	project "gitea.dev/services/projects"
	"gitea.dev/tests"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrivateRepoProject(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// not logged in user
	req := NewRequest(t, "GET", "/user31/-/projects")
	MakeRequest(t, req, http.StatusNotFound)

	sess := loginUser(t, "user1")
	req = NewRequest(t, "GET", "/user31/-/projects")
	sess.MakeRequest(t, req, http.StatusOK)
}

func TestMoveRepoProjectColumns(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})

	projectsUnit := repo2.MustGetUnit(t.Context(), unit.TypeProjects)
	assert.True(t, projectsUnit.ProjectsConfig().IsProjectsAllowed(repo_model.ProjectsModeRepo))

	project1 := project_model.Project{
		Title:        "new created project",
		RepoID:       repo2.ID,
		Type:         project_model.TypeRepository,
		TemplateType: project_model.TemplateTypeNone,
	}
	err := project_model.NewProject(t.Context(), &project1)
	assert.NoError(t, err)

	for i := range 3 {
		err = project_model.NewColumn(t.Context(), &project_model.Column{
			Title:     fmt.Sprintf("column %d", i+1),
			ProjectID: project1.ID,
		})
		assert.NoError(t, err)
	}

	columns, err := project_model.GetColumns(t.Context(), project1.ID, db.ListOptionsAll)
	assert.NoError(t, err)
	assert.Len(t, columns, 3)
	assert.EqualValues(t, 0, columns[0].Sorting)
	assert.EqualValues(t, 1, columns[1].Sorting)
	assert.EqualValues(t, 2, columns[2].Sorting)

	sess := loginUser(t, "user1")
	req := NewRequest(t, "GET", fmt.Sprintf("/%s/projects/%d", repo2.FullName(), project1.ID))
	sess.MakeRequest(t, req, http.StatusOK)

	req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/%s/projects/%d/move", repo2.FullName(), project1.ID), map[string]any{
		"columns": []map[string]any{
			{"columnID": columns[1].ID, "sorting": 0},
			{"columnID": columns[2].ID, "sorting": 1},
			{"columnID": columns[0].ID, "sorting": 2},
		},
	})
	sess.MakeRequest(t, req, http.StatusOK)

	columnsAfter, err := project_model.GetColumns(t.Context(), project1.ID, db.ListOptionsAll)
	assert.NoError(t, err)
	assert.Len(t, columnsAfter, 3)
	assert.Equal(t, columns[1].ID, columnsAfter[0].ID)
	assert.Equal(t, columns[2].ID, columnsAfter[1].ID)
	assert.Equal(t, columns[0].ID, columnsAfter[2].ID)

	assert.NoError(t, project_model.DeleteProjectByID(t.Context(), project1.ID))
}

func TestUpdateIssueProject(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	sess := loginUser(t, "user2")

	t.Run("AssignOnCreationNeedsWriter", func(t *testing.T) {
		newIssue := func(session *TestSession, title string, status int) {
			req := NewRequestWithValues(t, "POST", "/user2/repo1/issues/new", map[string]string{"title": title, "project_ids": "1"})
			session.MakeRequest(t, req, status)
		}
		newIssue(sess, "writer issue", http.StatusOK)
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 1, Title: "writer issue"})
		unittest.AssertExistsAndLoadBean(t, &project_model.ProjectIssue{IssueID: issue.ID, ProjectID: 1})
		newIssue(loginUser(t, "user4"), "reader issue", http.StatusNotFound)
		unittest.AssertNotExistsBean(t, &issues_model.Issue{RepoID: 1, Title: "reader issue"})
	})

	t.Run("SearchFollowsProjectChanges", func(t *testing.T) {
		assertIssue2Found := func(opts issue_indexer.SearchOptions) {
			t.Helper()
			opts.Keyword, opts.RepoIDs = "second", []int64{1}
			assert.EventuallyWithT(t, func(c *assert.CollectT) {
				ids, _, err := issue_indexer.SearchIssues(t.Context(), &opts)
				assert.NoError(c, err)
				assert.Contains(c, ids, int64(2))
			}, 10*time.Second, 10*time.Millisecond)
		}

		sess.MakeRequest(t, NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects?issue_ids=2", map[string]string{"id": ""}), http.StatusOK)
		assertIssue2Found(issue_indexer.SearchOptions{NoProjectOnly: true})

		sess.MakeRequest(t, NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects?issue_ids=2", map[string]string{"id": "1"}), http.StatusOK)
		assertIssue2Found(issue_indexer.SearchOptions{ProjectIDs: []int64{1}})

		sess.MakeRequest(t, NewRequest(t, "POST", "/user2/repo1/projects/1/delete"), http.StatusOK)
		assertIssue2Found(issue_indexer.SearchOptions{NoProjectOnly: true})
	})
}

func TestUpdateIssueProjectColumn(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// fixture: issue 3 is in project 1 of repo user2/repo1, column "In Progress" (id=2)
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 3})
	assert.EqualValues(t, 1, issue.RepoID)

	sess := loginUser(t, "user2")

	t.Run("MoveColumn", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects/column", map[string]string{
			"issue_id": "3",
			"id":       "3",
		})
		sess.MakeRequest(t, req, http.StatusOK)

		pi := unittest.AssertExistsAndLoadBean(t, &project_model.ProjectIssue{IssueID: 3})
		assert.EqualValues(t, 3, pi.ProjectColumnID)
	})

	t.Run("InvalidIssueID", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects/column", map[string]string{
			"issue_id": "0",
			"id":       "3",
		})
		sess.MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("WrongRepo", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects/column", map[string]string{
			"issue_id": "6",
			"id":       "3",
		})
		sess.MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("WrongProject", func(t *testing.T) {
		project2 := project_model.Project{
			Title:        "second project on repo1",
			RepoID:       1,
			Type:         project_model.TypeRepository,
			TemplateType: project_model.TemplateTypeNone,
		}
		require.NoError(t, project_model.NewProject(t.Context(), &project2))
		require.NoError(t, project_model.NewColumn(t.Context(), &project_model.Column{
			Title:     "other column",
			ProjectID: project2.ID,
		}))
		columns, err := project_model.GetColumns(t.Context(), project2.ID, db.ListOptionsAll)
		require.NoError(t, err)
		require.NotEmpty(t, columns)

		req := NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects/column", map[string]string{
			"issue_id": "1",
			"id":       strconv.FormatInt(columns[0].ID, 10),
		})
		sess.MakeRequest(t, req, http.StatusNotFound)
	})
}

func TestIssueSidebarProjectColumn(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// fixture: issue 5 (index=4) is in project 1 of repo user2/repo1, column "Done" (id=3)
	sess := loginUser(t, "user2")

	req := NewRequest(t, "GET", "/user2/repo1/issues/4")
	resp := sess.MakeRequest(t, req, http.StatusOK)
	htmlDoc := NewHTMLParser(t, resp.Body)

	cards := htmlDoc.Find(".flex-relaxed-list > .item.sidebar-project-card")
	assert.Equal(t, 1, cards.Length())

	title := cards.Find("a span.gt-ellipsis")
	assert.Contains(t, strings.TrimSpace(title.Text()), "First project")

	columnCombo := cards.Find(".issue-sidebar-combo.sidebar-project-column-combo")
	assert.Equal(t, 1, columnCombo.Length())

	defaultItem := columnCombo.Find(`.menu .item[data-value="1"]`)
	assert.Equal(t, 1, defaultItem.Length())

	inProgressItem := columnCombo.Find(`.menu .item[data-value="2"]`)
	assert.Equal(t, 1, inProgressItem.Length())
	doneItem := columnCombo.Find(`.menu .item[data-value="3"]`)
	assert.Equal(t, 1, doneItem.Length())

	comboVal, exists := columnCombo.Find("input.combo-value").Attr("value")
	assert.True(t, exists)
	assert.Equal(t, "3", comboVal)

	req = NewRequestWithValues(t, "POST", "/user2/repo1/issues/projects?issue_ids=5", map[string]string{"id": ""})
	sess.MakeRequest(t, req, http.StatusOK)

	req = NewRequest(t, "GET", "/user2/repo1/issues/4")
	resp = sess.MakeRequest(t, req, http.StatusOK)
	htmlDoc = NewHTMLParser(t, resp.Body)

	cards = htmlDoc.Find(".flex-relaxed-list > .item.sidebar-project-card")
	assert.Equal(t, 0, cards.Length())
}

// getProjectIssueIDs returns the IDs of the issues rendered as cards on the project board page.
func getProjectIssueIDs(t *testing.T, htmlDoc *HTMLDoc) (ids []int64) {
	t.Helper()
	htmlDoc.Find(".issue-card[data-issue]").Each(func(_ int, s *goquery.Selection) {
		id, err := strconv.ParseInt(s.AttrOr("data-issue", ""), 10, 64)
		require.NoError(t, err)
		ids = append(ids, id)
	})
	return ids
}

func getProjectMilestoneNames(htmlDoc *HTMLDoc) []string {
	return htmlDoc.Find(".list-header-filters a:has(.octicon-milestone)").Map(func(_ int, s *goquery.Selection) string {
		return strings.TrimSpace(s.Text())
	})
}

func TestRepoProjectFilter(t *testing.T) {
	// Project 1 is on repo 1 (user2/repo1) and has issues:
	//   issue 1 (milestone_id=0), issue 2 (milestone_id=1), issue 3 (milestone_id=3), issue 5 (milestone_id=0, closed)
	defer tests.PrepareTestEnv(t)()

	sess := loginUser(t, "user2")

	for _, test := range []struct {
		name     string
		query    string
		issueIDs []int64
	}{
		{"NoFilter", "", []int64{1, 2, 3, 5}},
		{"FilterByMilestone", "?milestone=1", []int64{2}},
		{"FilterByNoMilestone", "?milestone=-1", []int64{1, 5}},
		{"FilterByClosedMilestone", "?milestone=3", []int64{3}},
		{"FilterByOpenState", "?state=open", []int64{1, 2, 3}},
		{"FilterByClosedState", "?state=closed", []int64{5}},
		{"FilterByStateAndMilestone", "?state=open&milestone=-1", []int64{1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp := sess.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/projects/1"+test.query), http.StatusOK)
			htmlDoc := NewHTMLParser(t, resp.Body)
			assert.ElementsMatch(t, test.issueIDs, getProjectIssueIDs(t, htmlDoc))
			assert.Equal(t, []string{"milestone1", "milestone3"}, getProjectMilestoneNames(htmlDoc))
		})
	}
}

func TestOrgProjectFilter(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// org3 owns repo32 (public) which has issues 16 and 17
	org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
	issue16 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 16})
	issue17 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 17})
	user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

	// Create a milestone on repo32 and assign it to issue16
	milestone := &issues_model.Milestone{
		RepoID: repo.ID,
		Name:   "org-test-milestone",
	}
	require.NoError(t, issues_model.NewMilestone(t.Context(), milestone))
	require.NoError(t, issues_model.NewMilestone(t.Context(), &issues_model.Milestone{RepoID: repo.ID, Name: "unlinked-milestone"}))

	issue16.MilestoneID = milestone.ID
	require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue16, "milestone_id"))
	issue17.IsClosed = true
	require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue17, "is_closed"))

	// Create an org-level project
	project := project_model.Project{
		Title:        "org milestone filter test",
		OwnerID:      org.ID,
		Type:         project_model.TypeOrganization,
		TemplateType: project_model.TemplateTypeBasicKanban,
	}
	require.NoError(t, project_model.NewProject(t.Context(), &project))

	// Add issues to the project
	for _, issue := range []*issues_model.Issue{issue16, issue17} {
		_, _, err := issues_model.IssueAssignOrRemoveProject(t.Context(), issue, user1, []int64{project.ID})
		require.NoError(t, err)
	}

	sess := loginUser(t, "user1")
	projectURL := fmt.Sprintf("/org3/-/projects/%d", project.ID)

	anonymous := emptyTestSession(t)
	milestoneQuery := fmt.Sprintf("?milestone=%d", milestone.ID)
	for _, test := range []struct {
		name     string
		session  *TestSession
		query    string
		issueIDs []int64
	}{
		{"NoFilter", sess, "", []int64{issue16.ID, issue17.ID}},
		{"FilterByMilestone", sess, milestoneQuery, []int64{issue16.ID}},
		{"FilterByNoMilestone", sess, "?milestone=-1", []int64{issue17.ID}},
		{"FilterByState", sess, "?state=closed", []int64{issue17.ID}},
		{"AnonymousNoFilter", anonymous, "", []int64{issue16.ID, issue17.ID}},
		{"AnonymousFilterByMilestone", anonymous, milestoneQuery, []int64{issue16.ID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp := test.session.MakeRequest(t, NewRequest(t, "GET", projectURL+test.query), http.StatusOK)
			htmlDoc := NewHTMLParser(t, resp.Body)
			assert.ElementsMatch(t, test.issueIDs, getProjectIssueIDs(t, htmlDoc))
			assert.Equal(t, []string{milestone.Name}, getProjectMilestoneNames(htmlDoc))
		})
	}
}

func TestProjects(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	t.Run("PrivateLinkedPullRequest", func(t *testing.T) {
		require.NoError(t, db.Insert(t.Context(), &issues_model.Comment{
			Type:       issues_model.CommentTypePullRef,
			PosterID:   2,
			IssueID:    1,
			RefRepoID:  3,
			RefIssueID: 12,
			RefIsPull:  true,
		}))
		const linkedPR = `href="/org3/repo3/pulls/2"`

		resp := MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/projects/1"), http.StatusOK)
		assert.NotContains(t, resp.Body.String(), linkedPR)

		resp = loginUser(t, "user2").MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/projects/1"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), linkedPR)
	})
	t.Run("LoadIssuesAssigneesForProject", func(t *testing.T) {
		require.NoError(t, db.TruncateBeans(t.Context(), &project_model.ProjectIssue{}, &issues_model.IssueAssignees{}))
		require.NoError(t, db.Insert(t.Context(),
			&project_model.ProjectIssue{ProjectID: 1, IssueID: 1},
			&project_model.ProjectIssue{ProjectID: 1, IssueID: 6},
		))
		require.NoError(t, db.Insert(t.Context(),
			&issues_model.IssueAssignees{IssueID: 1, AssigneeID: 1},
			&issues_model.IssueAssignees{IssueID: 1, AssigneeID: 10},
			&issues_model.IssueAssignees{IssueID: 1, AssigneeID: 2},
			&issues_model.IssueAssignees{IssueID: 6, AssigneeID: 2},
			&issues_model.IssueAssignees{IssueID: 6, AssigneeID: 4},
		))
		assignees, err := project.LoadIssuesAssigneesForProject(t.Context(), 1)
		require.NoError(t, err)
		require.Len(t, assignees, 4)
		require.Equal(t, "user1", assignees[0].Name)
		require.Equal(t, "user10", assignees[1].Name)
		require.Equal(t, "user2", assignees[2].Name)
		require.Equal(t, "user4", assignees[3].Name)
	})
}
