// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/services/context"

	"github.com/stretchr/testify/assert"
)

func getChangeFilesOptions() *api.ChangeFilesOptions {
	newContent := "This is new text"
	updateContent := "This is updated text"
	newContentEncoded := base64.StdEncoding.EncodeToString([]byte(newContent))
	updateContentEncoded := base64.StdEncoding.EncodeToString([]byte(updateContent))
	return &api.ChangeFilesOptions{
		FileOptions: api.FileOptions{
			BranchName:    "master",
			NewBranchName: "master",
			Message:       "My update of new/file.txt",
			Author: api.Identity{
				Name:  "Anne Doe",
				Email: "annedoe@example.com",
			},
			Committer: api.Identity{
				Name:  "John Doe",
				Email: "johndoe@example.com",
			},
		},
		Files: []*api.ChangeFileOperation{
			{
				Operation:     "create",
				ContentBase64: newContentEncoded,
			},
			{
				Operation:     "update",
				ContentBase64: updateContentEncoded,
				SHA:           "103ff9234cefeee5ec5361d22b49fbb04d385885",
			},
			{
				Operation: "delete",
				SHA:       "103ff9234cefeee5ec5361d22b49fbb04d385885",
			},
		},
	}
}

func TestAPIChangeFiles(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})         // owner of the repo1 & repo16
		org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})          // owner of the repo3, is an org
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})         // owner of neither repos
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})   // public repo
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})   // public repo
		repo16 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 16}) // private repo
		fileID := 0

		// Get user2's token
		session := loginUser(t, user2.Name)
		token2 := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
		// Get user4's token
		session = loginUser(t, user4.Name)
		token4 := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

		for _, setup := range []struct {
			owner   *user_model.User
			repo    *repo_model.Repository
			fileIDs []int
		}{
			{user2, repo1, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 15}},
			{user2, repo16, []int{10, 11, 12}},
			{org3, repo3, []int{13, 14}},
		} {
			files := map[string]string{}
			for _, id := range setup.fileIDs {
				files[fmt.Sprintf("update/file%d.txt", id)] = "This is a NEW file"
				files[fmt.Sprintf("delete/file%d.txt", id)] = "This is a NEW file"
			}
			testCreateFileInBranch(t, setup.owner, setup.repo, createFileInBranchOptions{}, files)
		}

		// Test changing files in repo1 which user2 owns, try both with branch and empty branch
		for _, branch := range []string{"master", ""} {
			t.Run("Branch-"+branch, func(t *testing.T) {
				fileID++
				createTreePath := fmt.Sprintf("new/file%d.txt", fileID)
				updateTreePath := fmt.Sprintf("update/file%d.txt", fileID)
				deleteTreePath := fmt.Sprintf("delete/file%d.txt", fileID)
				changeFilesOptions := getChangeFilesOptions()
				changeFilesOptions.BranchName = branch
				changeFilesOptions.Files[0].Path = createTreePath
				changeFilesOptions.Files[1].Path = updateTreePath
				changeFilesOptions.Files[2].Path = deleteTreePath
				req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/%s/%s/contents", user2.Name, repo1.Name), &changeFilesOptions).
					AddTokenAuth(token2)
				resp := MakeRequest(t, req, http.StatusCreated)
				gitRepo, _ := git.OpenRepository(t.Context(), repo1)
				defer gitRepo.Close()
				commitID, _ := gitRepo.GetBranchCommitID(t.Context(), changeFilesOptions.NewBranchName)
				createLasCommit, _ := gitRepo.GetCommitByPath(t.Context(), createTreePath)
				updateLastCommit, _ := gitRepo.GetCommitByPath(t.Context(), updateTreePath)
				expectedCreateFileResponse := getExpectedFileResponseForCreate(apiFileResponseInfo{
					repoFullName:      fmt.Sprintf("%s/%s", user2.Name, repo1.Name),
					commitID:          commitID,
					treePath:          createTreePath,
					lastCommitSHA:     createLasCommit.ID.String(),
					lastCommitterWhen: createLasCommit.Committer.When,
					lastAuthorWhen:    createLasCommit.Author.When,
				})
				expectedUpdateFileResponse := getExpectedFileResponseForUpdate(apiFileResponseInfo{
					commitID:          commitID,
					treePath:          updateTreePath,
					lastCommitSHA:     updateLastCommit.ID.String(),
					lastCommitterWhen: updateLastCommit.Committer.When,
					lastAuthorWhen:    updateLastCommit.Author.When,
				})
				filesResponse := DecodeJSON(t, resp, &api.FilesResponse{})
				normalizeFileContentResponseCommitTime(filesResponse.Files[0])
				normalizeFileContentResponseCommitTime(filesResponse.Files[1])
				assert.Equal(t, expectedCreateFileResponse.Content, filesResponse.Files[0]) // check create file
				assert.Equal(t, expectedUpdateFileResponse.Content, filesResponse.Files[1]) // check update file
				assert.Equal(t, expectedCreateFileResponse.Commit.SHA, filesResponse.Commit.SHA)
				assert.Equal(t, expectedCreateFileResponse.Commit.HTMLURL, filesResponse.Commit.HTMLURL)
				assert.Equal(t, expectedCreateFileResponse.Commit.Author.Email, filesResponse.Commit.Author.Email)
				assert.Equal(t, expectedCreateFileResponse.Commit.Author.Name, filesResponse.Commit.Author.Name)
				assert.Equal(t, expectedCreateFileResponse.Commit.Committer.Email, filesResponse.Commit.Committer.Email)
				assert.Equal(t, expectedCreateFileResponse.Commit.Committer.Name, filesResponse.Commit.Committer.Name)
				assert.Nil(t, filesResponse.Files[2]) // test delete file
			})
		}

		for _, branch := range []struct {
			name          string
			forcePush     bool
			protected     bool
			status        int
			expectedError string
		}{
			// Test changing files in a new branch
			{"new_branch", false, false, http.StatusCreated, ""},
			// Test fails creating a file in a branch that already exists without force
			{"develop", false, false, http.StatusUnprocessableEntity, `"message":"branch already exists [name: develop]"`},
			// Test succeeds creating a file in a branch that already exists with force
			{"develop", true, false, http.StatusCreated, ""},
			// Test fails creating a file in a branch that already exists with force and branch protection enabled
			{"develop", true, true, http.StatusForbidden, `"message":"Branch develop is protected from force push"`},
		} {
			if branch.protected {
				protectionReq := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/branch_protections", &api.BranchProtection{
					RuleName:        "develop",
					BranchName:      "develop",
					Priority:        1,
					EnablePush:      true,
					EnableForcePush: false,
				}).AddTokenAuth(token2)
				MakeRequest(t, protectionReq, http.StatusCreated)
			}
			changeFilesOptions := getChangeFilesOptions()
			changeFilesOptions.BranchName = repo1.DefaultBranch
			changeFilesOptions.NewBranchName = branch.name
			changeFilesOptions.ForcePush = branch.forcePush
			fileID++
			createTreePath := fmt.Sprintf("new/file%d.txt", fileID)
			updateTreePath := fmt.Sprintf("update/file%d.txt", fileID)
			deleteTreePath := fmt.Sprintf("delete/file%d.txt", fileID)
			changeFilesOptions.Files[0].Path = createTreePath
			changeFilesOptions.Files[1].Path = updateTreePath
			changeFilesOptions.Files[2].Path = deleteTreePath
			url := fmt.Sprintf("/api/v1/repos/%s/%s/contents", user2.Name, repo1.Name)
			req := NewRequestWithJSON(t, "POST", url, &changeFilesOptions).
				AddTokenAuth(token2)
			resp := MakeRequest(t, req, branch.status)
			if branch.expectedError != "" {
				assert.Contains(t, resp.Body.String(), branch.expectedError)
				continue
			}
			filesResponse := DecodeJSON(t, resp, &api.FilesResponse{})
			expectedCreateSHA := "a635aa942442ddfdba07468cf9661c08fbdf0ebf"
			expectedCreateHTMLURL := fmt.Sprintf(setting.AppURL+"user2/repo1/src/branch/%s/new/file%d.txt", branch.name, fileID)
			expectedCreateDownloadURL := fmt.Sprintf(setting.AppURL+"user2/repo1/raw/branch/%s/new/file%d.txt", branch.name, fileID)
			expectedUpdateSHA := "08bd14b2e2852529157324de9c226b3364e76136"
			expectedUpdateHTMLURL := fmt.Sprintf(setting.AppURL+"user2/repo1/src/branch/%s/update/file%d.txt", branch.name, fileID)
			expectedUpdateDownloadURL := fmt.Sprintf(setting.AppURL+"user2/repo1/raw/branch/%s/update/file%d.txt", branch.name, fileID)
			assert.Equal(t, expectedCreateSHA, filesResponse.Files[0].SHA)
			assert.Equal(t, expectedCreateHTMLURL, *filesResponse.Files[0].HTMLURL)
			assert.Equal(t, expectedCreateDownloadURL, *filesResponse.Files[0].DownloadURL)
			assert.Equal(t, expectedUpdateSHA, filesResponse.Files[1].SHA)
			assert.Equal(t, expectedUpdateHTMLURL, *filesResponse.Files[1].HTMLURL)
			assert.Equal(t, expectedUpdateDownloadURL, *filesResponse.Files[1].DownloadURL)
			assert.Nil(t, filesResponse.Files[2])
			assert.Equal(t, changeFilesOptions.Message+"\n", filesResponse.Commit.Message)
		}

		// Test updating a file and renaming it
		changeFilesOptions := getChangeFilesOptions()
		changeFilesOptions.BranchName = repo1.DefaultBranch
		fileID++
		updateTreePath := fmt.Sprintf("update/file%d.txt", fileID)
		changeFilesOptions.Files = []*api.ChangeFileOperation{changeFilesOptions.Files[1]}
		changeFilesOptions.Files[0].FromPath = updateTreePath
		changeFilesOptions.Files[0].Path = "rename/" + updateTreePath
		url := fmt.Sprintf("/api/v1/repos/%s/%s/contents", user2.Name, repo1.Name)
		req := NewRequestWithJSON(t, "POST", url, &changeFilesOptions).
			AddTokenAuth(token2)
		resp := MakeRequest(t, req, http.StatusCreated)
		filesResponse := DecodeJSON(t, resp, &api.FilesResponse{})
		expectedUpdateSHA := "08bd14b2e2852529157324de9c226b3364e76136"
		expectedUpdateHTMLURL := fmt.Sprintf(setting.AppURL+"user2/repo1/src/branch/master/rename/update/file%d.txt", fileID)
		expectedUpdateDownloadURL := fmt.Sprintf(setting.AppURL+"user2/repo1/raw/branch/master/rename/update/file%d.txt", fileID)
		assert.Equal(t, expectedUpdateSHA, filesResponse.Files[0].SHA)
		assert.Equal(t, expectedUpdateHTMLURL, *filesResponse.Files[0].HTMLURL)
		assert.Equal(t, expectedUpdateDownloadURL, *filesResponse.Files[0].DownloadURL)

		// Test updating a file without a message
		changeFilesOptions = getChangeFilesOptions()
		changeFilesOptions.Message = ""
		changeFilesOptions.BranchName = repo1.DefaultBranch
		fileID++
		createTreePath := fmt.Sprintf("new/file%d.txt", fileID)
		updateTreePath = fmt.Sprintf("update/file%d.txt", fileID)
		deleteTreePath := fmt.Sprintf("delete/file%d.txt", fileID)
		changeFilesOptions.Files[0].Path = createTreePath
		changeFilesOptions.Files[1].Path = updateTreePath
		changeFilesOptions.Files[2].Path = deleteTreePath
		req = NewRequestWithJSON(t, "POST", url, &changeFilesOptions).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusCreated)
		filesResponse = DecodeJSON(t, resp, &api.FilesResponse{})
		expectedMessage := fmt.Sprintf("Add %v\nUpdate %v\nDelete %v\n", createTreePath, updateTreePath, deleteTreePath)
		assert.Equal(t, expectedMessage, filesResponse.Commit.Message)

		// Test updating a file with the wrong SHA
		fileID++
		updateTreePath = fmt.Sprintf("update/file%d.txt", fileID)
		changeFilesOptions = getChangeFilesOptions()
		changeFilesOptions.Files = []*api.ChangeFileOperation{changeFilesOptions.Files[1]}
		changeFilesOptions.Files[0].Path = updateTreePath
		correctSHA := changeFilesOptions.Files[0].SHA
		changeFilesOptions.Files[0].SHA = "badsha"
		req = NewRequestWithJSON(t, "POST", url, &changeFilesOptions).
			AddTokenAuth(token2)
		resp = MakeRequest(t, req, http.StatusUnprocessableEntity)
		expectedAPIError := &context.APIError{
			Message: "sha does not match [given: " + changeFilesOptions.Files[0].SHA + ", expected: " + correctSHA + "]",
			URL:     setting.API.SwaggerURL,
		}
		apiError := DecodeJSON(t, resp, &context.APIError{})
		assert.Equal(t, expectedAPIError, apiError)

		for _, permission := range []struct {
			owner  *user_model.User
			repo   *repo_model.Repository
			token  string
			status int
		}{
			// Test creating a file in repo1 by user4 who does not have write access
			{user2, repo16, token4, http.StatusNotFound},
			// Tests a repo with no token given so will fail
			{user2, repo16, "", http.StatusNotFound},
			// Test using access token for a private repo that the user of the token owns
			{user2, repo16, token2, http.StatusCreated},
			// Test using org repo "org3/repo3" where user2 is a collaborator
			{org3, repo3, token2, http.StatusCreated},
			// Test using org repo "org3/repo3" with no user token
			{org3, repo3, "", http.StatusNotFound},
			// Test using repo "user2/repo1" where user4 is a NOT collaborator
			{user2, repo1, token4, http.StatusForbidden},
		} {
			fileID++
			createTreePath = fmt.Sprintf("new/file%d.txt", fileID)
			updateTreePath = fmt.Sprintf("update/file%d.txt", fileID)
			deleteTreePath = fmt.Sprintf("delete/file%d.txt", fileID)
			changeFilesOptions = getChangeFilesOptions()
			changeFilesOptions.Files[0].Path = createTreePath
			changeFilesOptions.Files[1].Path = updateTreePath
			changeFilesOptions.Files[2].Path = deleteTreePath
			req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/%s/%s/contents", permission.owner.Name, permission.repo.Name), &changeFilesOptions)
			if permission.token != "" {
				req = req.AddTokenAuth(permission.token)
			}
			MakeRequest(t, req, permission.status)
		}
	})
}
