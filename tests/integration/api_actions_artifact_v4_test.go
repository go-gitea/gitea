// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	runnerv1 "gitea.dev/actionslib/runner/v1"
	actions_model "gitea.dev/models/actions"
	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	"gitea.dev/routers/api/actions"
	actions_service "gitea.dev/services/actions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func toProtoJSON(m protoreflect.ProtoMessage) io.Reader {
	resp, _ := protojson.Marshal(m)
	buf := bytes.Buffer{}
	buf.Write(resp)
	return &buf
}

func TestActionsArtifactV4UploadSingleFile(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	table := []struct {
		name        string
		version     int32
		contentType string
		blockID     bool
		noLength    bool
		append      int
		path        string
	}{
		{
			name:    "artifact",
			version: 4,
			path:    "artifact.zip",
		},
		{
			name:    "artifact2",
			version: 4,
			blockID: true,
		},
		{
			name:     "artifact3",
			version:  4,
			noLength: true,
		},
		{
			name:     "artifact4",
			version:  4,
			blockID:  true,
			noLength: true,
		},
		{
			name:    "artifact5",
			version: 7,
			blockID: true,
		},
		{
			name:     "artifact6",
			version:  7,
			append:   2,
			noLength: true,
		},
		{
			name:     "artifact7",
			version:  7,
			append:   3,
			blockID:  true,
			noLength: true,
		},
		{
			name:    "artifact8",
			version: 7,
			append:  4,
			blockID: true,
		},
		{
			name:        "artifact9.json",
			version:     7,
			contentType: "application/json",
		},
		{
			name:        "artifact10",
			version:     7,
			contentType: "application/zip",
			path:        "artifact10.zip",
		},
		{
			name:        "artifact11.zip",
			version:     7,
			contentType: "application/zip",
			path:        "artifact11.zip",
		},
	}

	for _, entry := range table {
		t.Run(entry.name, func(t *testing.T) {
			// acquire artifact upload url
			req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
				Version:                 entry.version,
				Name:                    entry.name,
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
				MimeType:                util.Iif(entry.contentType != "", wrapperspb.String(entry.contentType), nil),
			})).AddTokenAuth(token)
			resp := MakeRequest(t, req, http.StatusOK)
			var uploadResp actions.CreateArtifactResponse
			protojson.Unmarshal(resp.Body.Bytes(), &uploadResp)
			assert.True(t, uploadResp.Ok)
			assert.Contains(t, uploadResp.SignedUploadUrl, "/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact")

			h := sha256.New()

			blocks := make([]string, 0, util.Iif(entry.blockID, entry.append+1, 0))

			// get upload url
			for i := range entry.append + 1 {
				url := uploadResp.SignedUploadUrl
				// See https://learn.microsoft.com/en-us/rest/api/storageservices/append-block
				// See https://learn.microsoft.com/en-us/rest/api/storageservices/put-block
				if entry.blockID {
					blockID := base64.RawURLEncoding.EncodeToString(fmt.Append([]byte("SOME_BIG_BLOCK_ID_"), i))
					blocks = append(blocks, blockID)
					url += "&comp=block&blockid=" + blockID
				} else {
					url += "&comp=appendBlock"
				}

				// upload artifact chunk
				body := strings.Repeat("A", 1024)
				_, _ = h.Write([]byte(body))
				var bodyReader io.Reader = strings.NewReader(body)
				if entry.noLength {
					bodyReader = io.MultiReader(bodyReader)
				}
				req = NewRequestWithBody(t, "PUT", url, bodyReader)
				MakeRequest(t, req, http.StatusCreated)
			}

			if entry.blockID && entry.append > 0 {
				// https://learn.microsoft.com/en-us/rest/api/storageservices/put-block-list
				blockListURL := uploadResp.SignedUploadUrl + "&comp=blocklist"
				// upload artifact blockList
				blockList := &actions.BlockList{
					Latest: blocks,
				}
				rawBlockList, err := xml.Marshal(blockList)
				assert.NoError(t, err)
				req = NewRequestWithBody(t, "PUT", blockListURL, bytes.NewReader(rawBlockList))
				MakeRequest(t, req, http.StatusCreated)
			}

			sha := h.Sum(nil)

			t.Logf("Create artifact confirm")

			// confirm artifact upload
			req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{
				Name:                    entry.name,
				Size:                    int64(entry.append+1) * 1024,
				Hash:                    wrapperspb.String("sha256:" + hex.EncodeToString(sha)),
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
			})).
				AddTokenAuth(token)
			resp = MakeRequest(t, req, http.StatusOK)
			var finalizeResp actions.FinalizeArtifactResponse
			protojson.Unmarshal(resp.Body.Bytes(), &finalizeResp)
			assert.True(t, finalizeResp.Ok)

			artifact := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: finalizeResp.ArtifactId})
			if entry.contentType != "" {
				assert.Equal(t, entry.contentType, artifact.ContentEncodingOrType)
			} else {
				assert.Equal(t, "application/zip", artifact.ContentEncodingOrType)
			}
			if entry.path != "" {
				assert.Equal(t, entry.path, artifact.ArtifactPath)
			}
			assert.Equal(t, actions_model.ArtifactStatusUploadConfirmed, artifact.Status)
			assert.Equal(t, int64(entry.append+1)*1024, artifact.FileSize)
			assert.Equal(t, int64(entry.append+1)*1024, artifact.FileCompressedSize)
		})
	}
}

func TestActionsArtifactV4UploadSingleFileWrongChecksum(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	// acquire artifact upload url
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
		Version:                 4,
		Name:                    "artifact-invalid-checksum",
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var uploadResp actions.CreateArtifactResponse
	protojson.Unmarshal(resp.Body.Bytes(), &uploadResp)
	assert.True(t, uploadResp.Ok)
	assert.Contains(t, uploadResp.SignedUploadUrl, "/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact")

	// get upload url
	url := uploadResp.SignedUploadUrl + "&comp=block"

	// upload artifact chunk
	body := strings.Repeat("B", 1024)
	req = NewRequestWithBody(t, "PUT", url, strings.NewReader(body))
	MakeRequest(t, req, http.StatusCreated)

	t.Logf("Create artifact confirm")

	sha := sha256.Sum256([]byte(strings.Repeat("A", 1024)))

	// confirm artifact upload
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{
		Name:                    "artifact-invalid-checksum",
		Size:                    1024,
		Hash:                    wrapperspb.String("sha256:" + hex.EncodeToString(sha[:])),
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusInternalServerError)
}

func TestActionsArtifactV4UploadSingleFileWithRetentionDays(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	// acquire artifact upload url
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
		Version:                 4,
		ExpiresAt:               timestamppb.New(time.Now().Add(5 * 24 * time.Hour)),
		Name:                    "artifactWithRetentionDays",
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var uploadResp actions.CreateArtifactResponse
	protojson.Unmarshal(resp.Body.Bytes(), &uploadResp)
	assert.True(t, uploadResp.Ok)
	assert.Contains(t, uploadResp.SignedUploadUrl, "/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact")

	// get upload url
	url := uploadResp.SignedUploadUrl + "&comp=block"

	// upload artifact chunk
	body := strings.Repeat("A", 1024)
	req = NewRequestWithBody(t, "PUT", url, strings.NewReader(body))
	MakeRequest(t, req, http.StatusCreated)

	t.Logf("Create artifact confirm")

	sha := sha256.Sum256([]byte(body))

	// confirm artifact upload
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{
		Name:                    "artifactWithRetentionDays",
		Size:                    1024,
		Hash:                    wrapperspb.String("sha256:" + hex.EncodeToString(sha[:])),
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	var finalizeResp actions.FinalizeArtifactResponse
	protojson.Unmarshal(resp.Body.Bytes(), &finalizeResp)
	assert.True(t, finalizeResp.Ok)
}

func TestActionsArtifactV4UploadSingleFileWithPotentialHarmfulBlockID(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	// acquire artifact upload url
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
		Version:                 4,
		Name:                    "artifactWithPotentialHarmfulBlockID",
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var uploadResp actions.CreateArtifactResponse
	protojson.Unmarshal(resp.Body.Bytes(), &uploadResp)
	assert.True(t, uploadResp.Ok)
	assert.Contains(t, uploadResp.SignedUploadUrl, "/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact")

	// get upload urls
	url := uploadResp.SignedUploadUrl + "&comp=block&blockid=%2f..%2fmyfile"
	blockListURL := uploadResp.SignedUploadUrl + "&comp=blocklist"

	// upload artifact chunk
	body := strings.Repeat("A", 1024)
	req = NewRequestWithBody(t, "PUT", url, strings.NewReader(body))
	MakeRequest(t, req, http.StatusCreated)

	// verify that the exploit didn't work
	_, err = storage.Actions.Stat("myfile")
	assert.Error(t, err)

	// upload artifact blockList
	blockList := &actions.BlockList{
		Latest: []string{
			"/../myfile",
		},
	}
	rawBlockList, err := xml.Marshal(blockList)
	assert.NoError(t, err)
	req = NewRequestWithBody(t, "PUT", blockListURL, bytes.NewReader(rawBlockList))
	MakeRequest(t, req, http.StatusCreated)

	t.Logf("Create artifact confirm")

	sha := sha256.Sum256([]byte(body))

	// confirm artifact upload
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{
		Name:                    "artifactWithPotentialHarmfulBlockID",
		Size:                    1024,
		Hash:                    wrapperspb.String("sha256:" + hex.EncodeToString(sha[:])),
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	var finalizeResp actions.FinalizeArtifactResponse
	protojson.Unmarshal(resp.Body.Bytes(), &finalizeResp)
	assert.True(t, finalizeResp.Ok)
}

func TestActionsArtifactV4UploadSingleFileWithChunksOutOfOrder(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	table := []struct {
		name         string
		artifactName string
		serveDirect  bool
		contentType  string
	}{
		{name: "Upload-Zip", artifactName: "artifact-v4-upload", contentType: ""},
		{name: "Upload-Pdf", artifactName: "report-upload.pdf", contentType: "application/pdf"},
		{name: "Upload-Html", artifactName: "report-upload.html", contentType: "application/html"},
		{name: "ServeDirect-Zip", artifactName: "artifact-v4-upload-serve-direct", contentType: "", serveDirect: true},
		{name: "ServeDirect-Pdf", artifactName: "report-upload-serve-direct.pdf", contentType: "application/pdf", serveDirect: true},
		{name: "ServeDirect-Html", artifactName: "report-upload-serve-direct.html", contentType: "application/html", serveDirect: true},
	}

	for _, entry := range table {
		t.Run(entry.name, func(t *testing.T) {
			// Only AzureBlobStorageType supports ServeDirect Uploads
			switch setting.Actions.ArtifactStorage.Type {
			case setting.AzureBlobStorageType:
				defer test.MockVariableValue(&setting.Actions.ArtifactStorage.AzureBlobConfig.ServeDirect, entry.serveDirect)()
			default:
				if entry.serveDirect {
					t.Skip("for non-serve-direct only")
				}
			}
			// acquire artifact upload url
			req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
				Version:                 util.Iif[int32](entry.contentType != "", 7, 4),
				Name:                    entry.artifactName,
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
				MimeType:                util.Iif(entry.contentType != "", wrapperspb.String(entry.contentType), nil),
			})).AddTokenAuth(token)
			resp := MakeRequest(t, req, http.StatusOK)
			var uploadResp actions.CreateArtifactResponse
			protojson.Unmarshal(resp.Body.Bytes(), &uploadResp)
			assert.True(t, uploadResp.Ok)
			if !entry.serveDirect {
				assert.Contains(t, uploadResp.SignedUploadUrl, "/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact")
			}

			// get upload urls
			block1URL := uploadResp.SignedUploadUrl + "&comp=block&blockid=" + base64.RawURLEncoding.EncodeToString([]byte("block1"))
			block2URL := uploadResp.SignedUploadUrl + "&comp=block&blockid=" + base64.RawURLEncoding.EncodeToString([]byte("block2"))
			blockListURL := uploadResp.SignedUploadUrl + "&comp=blocklist"

			// upload artifact chunks
			bodyb := strings.Repeat("B", 1024)
			req = NewRequestWithBody(t, "PUT", block2URL, strings.NewReader(bodyb))
			if entry.serveDirect {
				req.Request.RequestURI = ""
				nresp, err := http.DefaultClient.Do(req.Request)
				require.NoError(t, err)
				nresp.Body.Close()
				require.Equal(t, http.StatusCreated, nresp.StatusCode)
			} else {
				MakeRequest(t, req, http.StatusCreated)
			}

			bodya := strings.Repeat("A", 1024)
			req = NewRequestWithBody(t, "PUT", block1URL, strings.NewReader(bodya))
			if entry.serveDirect {
				req.Request.RequestURI = ""
				nresp, err := http.DefaultClient.Do(req.Request)
				require.NoError(t, err)
				nresp.Body.Close()
				require.Equal(t, http.StatusCreated, nresp.StatusCode)
			} else {
				MakeRequest(t, req, http.StatusCreated)
			}

			// upload artifact blockList
			blockList := &actions.BlockList{
				Latest: []string{
					base64.RawURLEncoding.EncodeToString([]byte("block1")),
					base64.RawURLEncoding.EncodeToString([]byte("block2")),
				},
			}
			rawBlockList, err := xml.Marshal(blockList)
			assert.NoError(t, err)
			req = NewRequestWithBody(t, "PUT", blockListURL, bytes.NewReader(rawBlockList))
			if entry.serveDirect {
				req.Request.RequestURI = ""
				nresp, err := http.DefaultClient.Do(req.Request)
				require.NoError(t, err)
				nresp.Body.Close()
				require.Equal(t, http.StatusCreated, nresp.StatusCode)
			} else {
				MakeRequest(t, req, http.StatusCreated)
			}

			t.Logf("Create artifact confirm")

			sha := sha256.Sum256([]byte(bodya + bodyb))

			// confirm artifact upload
			req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{
				Name:                    entry.artifactName,
				Size:                    2048,
				Hash:                    wrapperspb.String("sha256:" + hex.EncodeToString(sha[:])),
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
			})).
				AddTokenAuth(token)
			resp = MakeRequest(t, req, http.StatusOK)
			var finalizeResp actions.FinalizeArtifactResponse
			protojson.Unmarshal(resp.Body.Bytes(), &finalizeResp)
			assert.True(t, finalizeResp.Ok)

			artifact := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: finalizeResp.ArtifactId})
			if entry.contentType != "" {
				assert.Equal(t, entry.contentType, artifact.ContentEncodingOrType)
			} else {
				assert.Equal(t, "application/zip", artifact.ContentEncodingOrType)
			}
			assert.Equal(t, actions_model.ArtifactStatusUploadConfirmed, artifact.Status)
			assert.Equal(t, int64(2048), artifact.FileSize)
			assert.Equal(t, int64(2048), artifact.FileCompressedSize)
		})
	}
}

func TestActionsArtifactV4DownloadSingle(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	table := []struct {
		Name               string
		ArtifactName       string
		FileName           string
		ServeDirect        bool
		ContentType        string
		ContentDisposition string
	}{
		{Name: "Download-Zip", ArtifactName: "artifact-v4-download", FileName: "artifact-v4-download.zip", ContentType: "application/zip"},
		{Name: "Download-Pdf", ArtifactName: "report.pdf", FileName: "report.pdf", ContentType: "application/pdf"},
		{Name: "Download-Html", ArtifactName: "report.html", FileName: "report.html", ContentType: "application/html"},
		{Name: "ServeDirect-Zip", ArtifactName: "artifact-v4-download", FileName: "artifact-v4-download.zip", ContentType: "application/zip", ServeDirect: true},
		{Name: "ServeDirect-Pdf", ArtifactName: "report.pdf", FileName: "report.pdf", ContentType: "application/pdf", ServeDirect: true},
		{Name: "ServeDirect-Html", ArtifactName: "report.html", FileName: "report.html", ContentType: "application/html", ServeDirect: true},
	}

	for _, entry := range table {
		t.Run(entry.Name, func(t *testing.T) {
			switch setting.Actions.ArtifactStorage.Type {
			case setting.AzureBlobStorageType:
				defer test.MockVariableValue(&setting.Actions.ArtifactStorage.AzureBlobConfig.ServeDirect, entry.ServeDirect)()
			case setting.S3StorageType:
				defer test.MockVariableValue(&setting.Actions.ArtifactStorage.S3Config.ServeDirect, entry.ServeDirect)()
			default:
				if entry.ServeDirect {
					t.Skip("for non-serve-direct only")
				}
			}

			// list artifacts by name
			req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/ListArtifacts", toProtoJSON(&actions.ListArtifactsRequest{
				NameFilter:              wrapperspb.String(entry.ArtifactName),
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
			})).AddTokenAuth(token)
			resp := MakeRequest(t, req, http.StatusOK)
			var listResp actions.ListArtifactsResponse
			require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &listResp))
			require.Len(t, listResp.Artifacts, 1)

			// list artifacts by id
			req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/ListArtifacts", toProtoJSON(&actions.ListArtifactsRequest{
				IdFilter:                wrapperspb.Int64(listResp.Artifacts[0].DatabaseId),
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
			})).AddTokenAuth(token)
			resp = MakeRequest(t, req, http.StatusOK)
			require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &listResp))
			assert.Len(t, listResp.Artifacts, 1)

			// acquire artifact download url
			req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL", toProtoJSON(&actions.GetSignedArtifactURLRequest{
				Name:                    entry.ArtifactName,
				WorkflowRunBackendId:    "792",
				WorkflowJobRunBackendId: "193",
			})).
				AddTokenAuth(token)
			resp = MakeRequest(t, req, http.StatusOK)
			var finalizeResp actions.GetSignedArtifactURLResponse
			require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &finalizeResp))
			assert.NotEmpty(t, finalizeResp.SignedUrl)

			body := strings.Repeat("D", 1024)
			var contentDisposition string
			if entry.ServeDirect {
				externalReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, finalizeResp.SignedUrl, nil)
				require.NoError(t, err)
				externalResp, err := http.DefaultClient.Do(externalReq)
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, externalResp.StatusCode)
				assert.Equal(t, entry.ContentType, externalResp.Header.Get("Content-Type"))
				contentDisposition = externalResp.Header.Get("Content-Disposition")
				buf := make([]byte, 1024)
				n, err := io.ReadAtLeast(externalResp.Body, buf, len(buf))
				externalResp.Body.Close()
				require.NoError(t, err)
				assert.Equal(t, len(buf), n)
				assert.Equal(t, body, string(buf))
			} else {
				req = NewRequest(t, "GET", finalizeResp.SignedUrl)
				resp = MakeRequest(t, req, http.StatusOK)
				assert.Equal(t, entry.ContentType, resp.Header().Get("Content-Type"))
				contentDisposition = resp.Header().Get("Content-Disposition")
				assert.Equal(t, body, resp.Body.String())
			}
			disposition, param, err := mime.ParseMediaType(contentDisposition)
			require.NoError(t, err)
			assert.Equal(t, "inline", disposition)
			assert.Equal(t, entry.FileName, param["filename"])
		})
	}
}

func TestActionsArtifactV4RunDownloadSinglePublicApi(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	// confirm artifact can be listed and found by name
	req := NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/runs/792/artifacts?name=artifact-v4-download", repo.FullName()), nil).
		AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var listResp api.ActionArtifactsResponse
	err := json.Unmarshal(resp.Body.Bytes(), &listResp)
	assert.NoError(t, err)
	assert.NotEmpty(t, listResp.Entries[0].ArchiveDownloadURL)
	assert.Equal(t, "artifact-v4-download", listResp.Entries[0].Name)

	// confirm artifact blob storage url can be retrieved
	req = NewRequestWithBody(t, "GET", listResp.Entries[0].ArchiveDownloadURL, nil).
		AddTokenAuth(token)

	resp = MakeRequest(t, req, http.StatusFound)

	// confirm artifact can be downloaded and has expected content
	req = NewRequestWithBody(t, "GET", resp.Header().Get("Location"), nil).
		AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)

	body := strings.Repeat("D", 1024)
	assert.Equal(t, body, resp.Body.String())
}

func TestActionsArtifactV4DownloadSinglePublicApi(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	// confirm artifact can be listed and found by name
	req := NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts?name=artifact-v4-download", repo.FullName()), nil).
		AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var listResp api.ActionArtifactsResponse
	err := json.Unmarshal(resp.Body.Bytes(), &listResp)
	assert.NoError(t, err)
	assert.NotEmpty(t, listResp.Entries[0].ArchiveDownloadURL)
	assert.Equal(t, "artifact-v4-download", listResp.Entries[0].Name)

	// confirm artifact blob storage url can be retrieved
	req = NewRequestWithBody(t, "GET", listResp.Entries[0].ArchiveDownloadURL, nil).
		AddTokenAuth(token)

	resp = MakeRequest(t, req, http.StatusFound)

	blobLocation := resp.Header().Get("Location")

	// confirm artifact can be downloaded without token and has expected content
	req = NewRequestWithBody(t, "GET", blobLocation, nil)
	resp = MakeRequest(t, req, http.StatusOK)
	body := strings.Repeat("D", 1024)
	assert.Equal(t, body, resp.Body.String())

	req = NewRequestWithBody(t, "GET", blobLocation, nil).AddTokenAuth(token)
	req.URL.RawQuery = ""
	notFoundResp := MakeRequest(t, req, http.StatusNotFound)

	otherRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	require.NotEqual(t, repo.ID, otherRepo.ID)
	for _, testCase := range []struct {
		name string
		path string
	}{
		{"other repository", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d/zip/raw", otherRepo.FullName(), listResp.Entries[0].ID)},
		{"missing artifact", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/0/zip/raw", repo.FullName())},
		{"missing repository", fmt.Sprintf("/api/v1/repos/%s/does-not-exist/actions/artifacts/%d/zip/raw", repo.OwnerName, listResp.Entries[0].ID)},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			invalidResp := MakeRequest(t, NewRequestWithBody(t, "GET", testCase.path, nil), http.StatusNotFound)
			assert.Equal(t, notFoundResp.Body.String(), invalidResp.Body.String())
		})
	}
}

func TestActionsArtifactV4DownloadSinglePublicApiPrivateRepo(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	// confirm artifact can be listed and found by name
	req := NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts?name=artifact-v4-download", repo.FullName()), nil).
		AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var listResp api.ActionArtifactsResponse
	err := json.Unmarshal(resp.Body.Bytes(), &listResp)
	assert.NoError(t, err)
	assert.Equal(t, int64(23), listResp.Entries[0].ID)
	assert.NotEmpty(t, listResp.Entries[0].ArchiveDownloadURL)
	assert.Equal(t, "artifact-v4-download", listResp.Entries[0].Name)

	// confirm artifact blob storage url can be retrieved
	req = NewRequestWithBody(t, "GET", listResp.Entries[0].ArchiveDownloadURL, nil).
		AddTokenAuth(token)

	resp = MakeRequest(t, req, http.StatusFound)

	blobLocation := resp.Header().Get("Location")
	// confirm artifact can be downloaded without token and has expected content
	req = NewRequestWithBody(t, "GET", blobLocation, nil)
	resp = MakeRequest(t, req, http.StatusOK)
	body := strings.Repeat("D", 1024)
	assert.Equal(t, body, resp.Body.String())

	// confirm artifact can not be downloaded without query
	req = NewRequestWithBody(t, "GET", blobLocation, nil)
	req.URL.RawQuery = ""
	_ = MakeRequest(t, req, http.StatusNotFound)
}

func TestActionsArtifactV4ListAndGetPublicApi(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	// confirm artifact can be listed
	req := NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts", repo.FullName()), nil).
		AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var listResp api.ActionArtifactsResponse
	err := json.Unmarshal(resp.Body.Bytes(), &listResp)
	assert.NoError(t, err)

	for _, artifact := range listResp.Entries {
		assert.Contains(t, artifact.URL, fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d", repo.FullName(), artifact.ID))
		assert.Contains(t, artifact.ArchiveDownloadURL, fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d/zip", repo.FullName(), artifact.ID))
		req = NewRequestWithBody(t, "GET", artifact.URL, nil).
			AddTokenAuth(token)

		resp = MakeRequest(t, req, http.StatusOK)
		var artifactResp api.ActionArtifact
		err := json.Unmarshal(resp.Body.Bytes(), &artifactResp)
		assert.NoError(t, err)

		assert.Equal(t, artifact.ID, artifactResp.ID)
		assert.Equal(t, artifact.Name, artifactResp.Name)
		assert.Equal(t, artifact.SizeInBytes, artifactResp.SizeInBytes)
		assert.Equal(t, artifact.URL, artifactResp.URL)
		assert.Equal(t, artifact.ArchiveDownloadURL, artifactResp.ArchiveDownloadURL)
	}
}

func TestActionsArtifactV4ArtifactAccess(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		repoID     int64
		suffix     string
		statusCode int
	}{
		{"GetArtifactMismatchedRepoNotFound", 1, "", http.StatusNotFound},
		{"DownloadArtifactMismatchedRepoNotFound", 1, "/zip", http.StatusNotFound},
		{"DownloadArtifactCorrectRepoFound", 4, "/zip", http.StatusFound},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			defer prepareTestEnvActionsArtifacts(t)()

			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: testCase.repoID})
			user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
			session := loginUser(t, user.Name)
			token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

			req := NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d%s", repo.FullName(), 22, testCase.suffix), nil).
				AddTokenAuth(token)
			MakeRequest(t, req, testCase.statusCode)
		})
	}
}

func TestActionsArtifactV4Delete(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()

	token, err := actions_service.CreateAuthorizationToken(48, 792, 193)
	assert.NoError(t, err)

	// delete artifact by name
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/DeleteArtifact", toProtoJSON(&actions.DeleteArtifactRequest{
		Name:                    "artifact-v4-download",
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var deleteResp actions.DeleteArtifactResponse
	protojson.Unmarshal(resp.Body.Bytes(), &deleteResp)
	assert.True(t, deleteResp.Ok)

	// confirm artifact is no longer accessible by GetSignedArtifactURL
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL", toProtoJSON(&actions.GetSignedArtifactURLRequest{
		Name:                    "artifact-v4-download",
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).
		AddTokenAuth(token)
	_ = MakeRequest(t, req, http.StatusNotFound)

	// confirm artifact is no longer enumerateable by ListArtifacts and returns length == 0 without error
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/ListArtifacts", toProtoJSON(&actions.ListArtifactsRequest{
		NameFilter:              wrapperspb.String("artifact-v4-download"),
		WorkflowRunBackendId:    "792",
		WorkflowJobRunBackendId: "193",
	})).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	var listResp actions.ListArtifactsResponse
	protojson.Unmarshal(resp.Body.Bytes(), &listResp)
	assert.Empty(t, listResp.Artifacts)
}

func TestActionsArtifactV4DeletePublicApi(t *testing.T) {
	for _, testCase := range []struct {
		scope        auth_model.AccessTokenScope
		deleteStatus int
		getStatus    int
	}{
		{auth_model.AccessTokenScopeWriteRepository, http.StatusNoContent, http.StatusNotFound},
		{auth_model.AccessTokenScopeReadRepository, http.StatusForbidden, http.StatusOK},
	} {
		t.Run(string(testCase.scope), func(t *testing.T) {
			defer prepareTestEnvActionsArtifacts(t)()

			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
			user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
			session := loginUser(t, user.Name)
			token := getTokenForLoggedInUser(t, session, testCase.scope)

			// confirm artifacts exists
			req := NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d", repo.FullName(), 22), nil).
				AddTokenAuth(token)
			MakeRequest(t, req, http.StatusOK)

			// delete artifact by id
			req = NewRequestWithBody(t, "DELETE", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d", repo.FullName(), 22), nil).
				AddTokenAuth(token)
			MakeRequest(t, req, testCase.deleteStatus)

			req = NewRequestWithBody(t, "GET", fmt.Sprintf("/api/v1/repos/%s/actions/artifacts/%d", repo.FullName(), 22), nil).
				AddTokenAuth(token)
			MakeRequest(t, req, testCase.getStatus)
		})
	}
}

func testActionRunAttemptArtifactV4(t *testing.T, repo *repo_model.Repository, session *TestSession, runner *mockRunner) {
	req := NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/actions/run?workflow=%s", repo.OwnerName, repo.Name, "run-attempt-artifact.yml"), map[string]string{
		"ref": "refs/heads/main",
	})
	session.MakeRequest(t, req, http.StatusSeeOther)

	// first run
	task1 := runner.fetchTask(t)
	_, job1, run := getTaskAndJobAndRunByTaskID(t, task1.Id)
	require.NotZero(t, job1.RunAttemptID)
	taskToken1 := task1.Context.GetFields()["gitea_runtime_token"].GetStringValue()
	require.NotEmpty(t, taskToken1)
	uploadTestArtifactFileV4(t, run.ID, job1.ID, taskToken1, "artifact-attempt-1", strings.Repeat("A", 32))
	uploadTestArtifactFileV4(t, run.ID, job1.ID, taskToken1, "artifact-shared", strings.Repeat("C", 32))
	attempt1Names := listArtifactNamesForRunV4(t, run.ID, job1.ID, taskToken1)
	assert.Equal(t, []string{"artifact-attempt-1", "artifact-shared"}, attempt1Names)

	runner.execTask(t, task1, &mockTaskOutcome{result: runnerv1.Result_RESULT_SUCCESS})

	// rerun
	req = NewRequest(t, "POST", fmt.Sprintf("/%s/%s/actions/runs/%d/rerun", repo.OwnerName, repo.Name, run.ID))
	session.MakeRequest(t, req, http.StatusOK)
	task2 := runner.fetchTask(t)
	_, job2, _ := getTaskAndJobAndRunByTaskID(t, task2.Id)
	require.NotZero(t, job2.RunAttemptID)
	assert.NotEqual(t, job1.RunAttemptID, job2.RunAttemptID)
	taskToken2 := task2.Context.GetFields()["gitea_runtime_token"].GetStringValue()
	require.NotEmpty(t, taskToken2)
	uploadTestArtifactFileV4(t, run.ID, job2.ID, taskToken2, "artifact-attempt-2", strings.Repeat("B", 32))
	uploadTestArtifactFileV4(t, run.ID, job2.ID, taskToken2, "artifact-shared", strings.Repeat("D", 32))
	attempt2Names := listArtifactNamesForRunV4(t, run.ID, job2.ID, taskToken2)
	assert.Equal(t, []string{"artifact-attempt-2", "artifact-shared"}, attempt2Names)
	assert.NotContains(t, attempt2Names, "artifact-attempt-1")

	// "artifact-attempt-1" belongs to the first attempt, so the rerun token cannot access it
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL", toProtoJSON(&actions.GetSignedArtifactURLRequest{
		Name:                    "artifact-attempt-1",
		WorkflowRunBackendId:    strconv.FormatInt(run.ID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(job2.ID, 10),
	})).AddTokenAuth(taskToken2)
	MakeRequest(t, req, http.StatusNotFound)

	// the run-scoped repo API should list finalized v4 artifacts from all attempts
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/actions/runs/%d/artifacts", repo.OwnerName, repo.Name, run.ID))
	resp := session.MakeRequest(t, req, http.StatusOK)
	var runArtifactsResp api.ActionArtifactsResponse
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &runArtifactsResp))
	require.Len(t, runArtifactsResp.Entries, 4)
	runArtifactNames := make([]string, 0, len(runArtifactsResp.Entries))
	for _, artifact := range runArtifactsResp.Entries {
		runArtifactNames = append(runArtifactNames, artifact.Name)
	}
	assert.ElementsMatch(t, []string{"artifact-attempt-1", "artifact-shared", "artifact-attempt-2", "artifact-shared"}, runArtifactNames)

	// the result should contain 2 artifacts when query by name=artifact-shared
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/actions/runs/%d/artifacts?name=artifact-shared", repo.OwnerName, repo.Name, run.ID))
	resp = session.MakeRequest(t, req, http.StatusOK)
	var sharedArtifactsResp api.ActionArtifactsResponse
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &sharedArtifactsResp))
	require.Len(t, sharedArtifactsResp.Entries, 2)
	assert.Equal(t, strings.Repeat("C", 32), downloadRepoArtifactV4Content(t, session, sharedArtifactsResp.Entries[0].ArchiveDownloadURL))
	assert.Equal(t, strings.Repeat("D", 32), downloadRepoArtifactV4Content(t, session, sharedArtifactsResp.Entries[1].ArchiveDownloadURL))
}

func downloadArtifactContentV4ByTask(t *testing.T, runID, jobID int64, taskToken, artifactName string) string {
	t.Helper()

	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL", toProtoJSON(&actions.GetSignedArtifactURLRequest{
		Name:                    artifactName,
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
	})).AddTokenAuth(taskToken)
	resp := MakeRequest(t, req, http.StatusOK)
	var urlResp actions.GetSignedArtifactURLResponse
	require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &urlResp))
	require.NotEmpty(t, urlResp.SignedUrl)

	return MakeRequest(t, NewRequest(t, "GET", urlResp.SignedUrl), http.StatusOK).Body.String()
}

// createTestArtifactV4 only creates the artifact record, leaving it pending until it is uploaded and finalized
func createTestArtifactV4(t *testing.T, runID, jobID int64, authToken, artifactName string) string {
	t.Helper()

	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{
		Version:                 4,
		Name:                    artifactName,
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
		MimeType:                wrapperspb.String("application/zip"),
	})).AddTokenAuth(authToken)
	resp := MakeRequest(t, req, http.StatusOK)
	var createResp actions.CreateArtifactResponse
	require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &createResp))
	require.True(t, createResp.Ok)
	return createResp.SignedUploadUrl
}

func uploadTestArtifactFileV4(t *testing.T, runID, jobID int64, authToken, artifactName, content string) {
	t.Helper()

	signedUploadURL := createTestArtifactV4(t, runID, jobID, authToken, artifactName)
	req := NewRequestWithBody(t, "PUT", signedUploadURL+"&comp=appendBlock", strings.NewReader(content))
	MakeRequest(t, req, http.StatusCreated)

	sum := sha256.Sum256([]byte(content))
	req = NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{
		Name:                    artifactName,
		Size:                    int64(len(content)),
		Hash:                    wrapperspb.String("sha256:" + hex.EncodeToString(sum[:])),
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
	})).AddTokenAuth(authToken)
	resp := MakeRequest(t, req, http.StatusOK)
	var finalizeResp actions.FinalizeArtifactResponse
	require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &finalizeResp))
	require.True(t, finalizeResp.Ok)
}

func listArtifactsForRunV4(t *testing.T, taskToken string, req *actions.ListArtifactsRequest) []*actions.ListArtifactsResponse_MonolithArtifact {
	t.Helper()

	httpReq := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/ListArtifacts", toProtoJSON(req)).AddTokenAuth(taskToken)
	resp := MakeRequest(t, httpReq, http.StatusOK)
	var listResp actions.ListArtifactsResponse
	require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &listResp))
	return listResp.Artifacts
}

func listArtifactNamesForRunV4(t *testing.T, runID, jobID int64, taskToken string) []string {
	t.Helper()

	artifacts := listArtifactsForRunV4(t, taskToken, &actions.ListArtifactsRequest{
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
	})

	names := make([]string, 0, len(artifacts))
	for _, item := range artifacts {
		names = append(names, item.Name)
	}
	return names
}

func listArtifactIDForRunV4(t *testing.T, runID, jobID int64, taskToken, artifactName string) int64 {
	t.Helper()

	artifacts := listArtifactsForRunV4(t, taskToken, &actions.ListArtifactsRequest{
		NameFilter:              wrapperspb.String(artifactName),
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
	})
	require.Len(t, artifacts, 1)
	return artifacts[0].DatabaseId
}

func listArtifactsByIDV4(t *testing.T, runID, jobID, artifactID int64, taskToken string) []*actions.ListArtifactsResponse_MonolithArtifact {
	t.Helper()

	return listArtifactsForRunV4(t, taskToken, &actions.ListArtifactsRequest{
		IdFilter:                wrapperspb.Int64(artifactID),
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
	})
}

func downloadRepoArtifactV4Content(t *testing.T, session *TestSession, archiveDownloadURL string) string {
	t.Helper()

	req := NewRequest(t, "GET", archiveDownloadURL)
	resp := session.MakeRequest(t, req, http.StatusFound)
	req = NewRequest(t, "GET", resp.Header().Get("Location"))
	resp = MakeRequest(t, req, http.StatusOK)
	return resp.Body.String()
}

func TestActionsArtifactV4StorageCompression(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()

	const (
		runID  int64 = 792
		jobID  int64 = 193
		taskID int64 = 48
	)
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)

	compressiblePayload := strings.Repeat("actions-artifact-compression-test-line-0123456789\n", 1000)
	uploadTestArtifactFileV4(t, runID, jobID, token, "compressed-artifact", compressiblePayload)

	artID := listArtifactIDForRunV4(t, runID, jobID, token, "compressed-artifact")
	art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: artID})
	assert.Equal(t, actions_model.StorageEncodingZstdSeekable, art.StorageEncoding)
	assert.Equal(t, int64(len(compressiblePayload)), art.FileSize)
	assert.Less(t, art.FileCompressedSize, art.FileSize)

	// Retry after losing the first response must preserve the original storage pointer.
	digest := sha256.Sum256([]byte(compressiblePayload))
	for _, tc := range []struct {
		checksum string
		status   int
	}{{"sha256:" + hex.EncodeToString(digest[:]), http.StatusOK}, {"sha256:" + strings.Repeat("0", 64), http.StatusConflict}} {
		request := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: "compressed-artifact", Size: int64(len(compressiblePayload)), Hash: wrapperspb.String(tc.checksum), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
		MakeRequest(t, request, tc.status)
		current := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: artID})
		assert.Equal(t, art.StoragePath, current.StoragePath)
	}

	// GetSignedArtifactURL must return Gitea's decoding URL and serve exact original bytes.
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL", toProtoJSON(&actions.GetSignedArtifactURLRequest{
		Name:                    "compressed-artifact",
		WorkflowRunBackendId:    strconv.FormatInt(runID, 10),
		WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10),
	})).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	var signResp actions.GetSignedArtifactURLResponse
	require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &signResp))
	assert.Contains(t, signResp.SignedUrl, "DownloadArtifact")

	// Full download matches byte-for-byte.
	dlResp := MakeRequest(t, NewRequest(t, "GET", signResp.SignedUrl), http.StatusOK)
	assert.Equal(t, compressiblePayload, dlResp.Body.String())

	// Range request works transparently on seekable zstd.
	rangeReq := NewRequest(t, "GET", signResp.SignedUrl)
	rangeReq.Header.Set("Range", "bytes=100-199")
	rangeResp := MakeRequest(t, rangeReq, http.StatusPartialContent)
	assert.Equal(t, compressiblePayload[100:200], rangeResp.Body.String())

	// Changing policy to none still allows reading previously compressed artifacts.
	setting.Actions.ArtifactStorageCompression = setting.ArtifactCompressionNone
	dlAfterDisable := MakeRequest(t, NewRequest(t, "GET", signResp.SignedUrl), http.StatusOK)
	assert.Equal(t, compressiblePayload, dlAfterDisable.Body.String())
}

type countedAzureArtifactStorage struct {
	storage.ObjectStorage
	opens []string
}

func (s *countedAzureArtifactStorage) Open(path string) (storage.Object, error) {
	s.opens = append(s.opens, path)
	return s.ObjectStorage.Open(path)
}

func TestActionsArtifactV4AzureSinglePass(t *testing.T) {
	endpoint := os.Getenv("TEST_AZURESTORAGE_ENDPOINT")
	if endpoint == "" {
		t.Skip("isolated Azure emulator endpoint not configured")
	}
	defer prepareTestEnvActionsArtifacts(t)()
	cfg := &setting.Storage{Type: setting.AzureBlobStorageType, AzureBlobConfig: setting.AzureBlobStorageConfig{Endpoint: endpoint, AccountName: "devstoreaccount1", AccountKey: "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==", Container: "artifact-test-" + uuid.New().String(), ServeDirect: true}}
	st, err := storage.NewStorage(setting.AzureBlobStorageType, cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, storage.Clean(st)) }()
	counter := &countedAzureArtifactStorage{ObjectStorage: st}
	defer test.MockVariableValue(&storage.ActionsArtifacts, storage.ObjectStorage(counter))()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorage, cfg)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	const name = "azure-single-pass"
	signed := createTestArtifactV4(t, runID, jobID, token, name)
	data := strings.Repeat("azure single pass payload\n", 40000)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, signed, strings.NewReader(data))
	require.NoError(t, err)
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	response, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusCreated, response.StatusCode)
	hash := sha256.Sum256([]byte(data))
	finalize := func(checksum string, expected int) {
		request := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: name, Size: int64(len(data)), Hash: wrapperspb.String(checksum), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
		MakeRequest(t, request, expected)
	}
	checksum := "sha256:" + hex.EncodeToString(hash[:])
	finalize(checksum, http.StatusOK)
	artID := listArtifactIDForRunV4(t, runID, jobID, token, name)
	art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: artID})
	require.True(t, art.IsZstdSeekable())
	require.Len(t, counter.opens, 2)
	require.Equal(t, art.StoragePath, counter.opens[1])
	require.NotEqual(t, counter.opens[0], counter.opens[1])
	_, err = st.Stat(counter.opens[0])
	require.Error(t, err)
	finalize(checksum, http.StatusOK)
	finalize("sha256:"+strings.Repeat("0", 64), http.StatusConflict)
	current := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: artID})
	require.Equal(t, art.StoragePath, current.StoragePath)
	reader, err := actions_service.OpenArtifactReader(st, current)
	require.NoError(t, err)
	decoded, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, data, string(decoded))
}

type failSignedArtifactURLStorage struct{ storage.ObjectStorage }

func (s failSignedArtifactURLStorage) ServeDirectURL(path, name, method string, opts *storage.ServeDirectOptions) (*url.URL, error) {
	return nil, errors.New("injected signed URL failure")
}

func TestActionsArtifactV4AzureReplacementPreservesObjectOnError(t *testing.T) {
	endpoint := os.Getenv("TEST_AZURESTORAGE_ENDPOINT")
	if endpoint == "" {
		t.Skip("isolated Azure emulator endpoint not configured")
	}
	defer prepareTestEnvActionsArtifacts(t)()
	cfg := &setting.Storage{Type: setting.AzureBlobStorageType, AzureBlobConfig: setting.AzureBlobStorageConfig{Endpoint: endpoint, AccountName: "devstoreaccount1", AccountKey: "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==", Container: "artifact-test-" + uuid.New().String(), ServeDirect: true}}
	st, err := storage.NewStorage(setting.AzureBlobStorageType, cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, storage.Clean(st)) }()
	defer test.MockVariableValue(&storage.ActionsArtifacts, st)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorage, cfg)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	const name = "azure-replacement"
	signed := createTestArtifactV4(t, runID, jobID, token, name)
	data := strings.Repeat("verified upload data\n", 1000)
	put, err := http.NewRequestWithContext(t.Context(), http.MethodPut, signed, strings.NewReader(data))
	require.NoError(t, err)
	put.Header.Set("x-ms-blob-type", "BlockBlob")
	resp, err := http.DefaultClient.Do(put)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	hash := sha256.Sum256([]byte(data))
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: name, Size: int64(len(data)), Hash: wrapperspb.String("sha256:" + hex.EncodeToString(hash[:])), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	id := listArtifactIDForRunV4(t, runID, jobID, token, name)
	old := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	require.NotEmpty(t, old.StoragePath)
	reset := test.MockVariableValue(&storage.ActionsArtifacts, storage.ObjectStorage(failSignedArtifactURLStorage{st}))
	request := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact", toProtoJSON(&actions.CreateArtifactRequest{Version: 4, Name: name, WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10), MimeType: wrapperspb.String("application/zip")})).AddTokenAuth(token)
	MakeRequest(t, request, http.StatusInternalServerError)
	reset()
	current := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	require.Equal(t, old.StoragePath, current.StoragePath)
	require.Equal(t, old.Status, current.Status)
	reader, err := actions_service.OpenArtifactReader(st, current)
	require.NoError(t, err)
	actual, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, data, string(actual))
	newURL := createTestArtifactV4(t, runID, jobID, token, name)
	require.NotEqual(t, signed, newURL)
	current = unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	require.NotEqual(t, old.StoragePath, current.StoragePath)
	require.Equal(t, actions_model.ArtifactStatusUploadPending, current.Status)
	_, err = st.Stat(old.StoragePath)
	require.Error(t, err)
}

func TestActionsArtifactV4UploadGenerationIsolation(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	const name = "generation-isolation"
	oldURL := createTestArtifactV4(t, runID, jobID, token, name)
	oldData := strings.Repeat("old content\n", 1000)
	MakeRequest(t, NewRequestWithBody(t, "PUT", oldURL+"&comp=appendBlock", strings.NewReader(oldData)), http.StatusCreated)
	newURL := createTestArtifactV4(t, runID, jobID, token, name)
	require.NotEqual(t, oldURL, newURL)
	MakeRequest(t, NewRequestWithBody(t, "PUT", oldURL+"&comp=appendBlock", strings.NewReader(oldData)), http.StatusConflict)
	MakeRequest(t, NewRequestWithBody(t, "PUT", oldURL+"&comp=blocklist", strings.NewReader("<BlockList/>")), http.StatusConflict)
	oldParsed, err := url.Parse(oldURL)
	require.NoError(t, err)
	newParsed, err := url.Parse(newURL)
	require.NoError(t, err)
	q := oldParsed.Query()
	q.Set("generation", newParsed.Query().Get("generation"))
	oldParsed.RawQuery = q.Encode()
	MakeRequest(t, NewRequestWithBody(t, "PUT", oldParsed.String()+"&comp=appendBlock", strings.NewReader(oldData)), http.StatusUnauthorized)
	newData := strings.Repeat("new content\n", 1000)
	MakeRequest(t, NewRequestWithBody(t, "PUT", newURL+"&comp=appendBlock", strings.NewReader(newData)), http.StatusCreated)
	finalize := func(data string, status int) {
		sum := sha256.Sum256([]byte(data))
		request := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: name, Size: int64(len(data)), Hash: wrapperspb.String("sha256:" + hex.EncodeToString(sum[:])), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
		MakeRequest(t, request, status)
	}
	finalize(oldData, http.StatusInternalServerError)
	finalize(newData, http.StatusOK)
	finalize(newData, http.StatusOK)
	MakeRequest(t, NewRequestWithBody(t, "PUT", newURL+"&comp=appendBlock", strings.NewReader(newData)), http.StatusConflict)
	id := listArtifactIDForRunV4(t, runID, jobID, token, name)
	art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	r, err := actions_service.OpenArtifactReader(storage.ActionsArtifacts, art)
	require.NoError(t, err)
	actual, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, newData, string(actual))
}

type gatedArtifactAppendReader struct {
	io.Reader
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *gatedArtifactAppendReader) Read(p []byte) (int, error) {
	r.once.Do(func() { close(r.entered); <-r.release })
	return r.Reader.Read(p)
}

func TestActionsArtifactV4ConcurrentAppend(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	const name = "concurrent-append"
	signed := createTestArtifactV4(t, runID, jobID, token, name)
	first, second := strings.Repeat("first chunk\n", 1000), strings.Repeat("second chunk\n", 1000)
	gate := &gatedArtifactAppendReader{Reader: strings.NewReader(first), entered: make(chan struct{}), release: make(chan struct{})}
	firstReq := NewRequestWithBody(t, "PUT", signed+"&comp=appendBlock", gate)
	secondReq := NewRequestWithBody(t, "PUT", signed+"&comp=appendBlock", strings.NewReader(second))
	var wg sync.WaitGroup
	wg.Go(func() { MakeRequest(t, firstReq, http.StatusCreated) })
	select {
	case <-gate.entered:
	case <-time.After(5 * time.Second):
		close(gate.release)
		wg.Wait()
		t.Fatal("first append did not start")
	}
	started := make(chan struct{})
	wg.Go(func() { close(started); MakeRequest(t, secondReq, http.StatusCreated) })
	<-started
	// Keep the first upload in progress while the second request enters the handler.
	time.Sleep(100 * time.Millisecond)
	close(gate.release)
	wg.Wait()
	data := first + second
	sum := sha256.Sum256([]byte(data))
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: name, Size: int64(len(data)), Hash: wrapperspb.String("sha256:" + hex.EncodeToString(sum[:])), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	id := listArtifactIDForRunV4(t, runID, jobID, token, name)
	art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	reader, err := actions_service.OpenArtifactReader(storage.ActionsArtifacts, art)
	require.NoError(t, err)
	actual, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, data, string(actual))
}

func TestActionsArtifactV4S3DirectDownloads(t *testing.T) {
	if setting.Actions.ArtifactStorage.Type != setting.S3StorageType {
		t.Skip("requires isolated S3 artifact integration configuration")
	}
	defer prepareTestEnvActionsArtifacts(t)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorage.S3Config.ServeDirect, true)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, payload string
		compressed    bool
	}{{"direct-raw", "a short artifact", false}, {"direct-compressed", strings.Repeat("compressible archive bytes\n", 1000), true}} {
		t.Run(tc.name, func(t *testing.T) {
			uploadTestArtifactFileV4(t, runID, jobID, token, tc.name, tc.payload)
			id := listArtifactIDForRunV4(t, runID, jobID, token, tc.name)
			art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
			require.Equal(t, tc.compressed, art.IsZstdSeekable())
			req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL", toProtoJSON(&actions.GetSignedArtifactURLRequest{Name: tc.name, WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
			resp := MakeRequest(t, req, http.StatusOK)
			var signed actions.GetSignedArtifactURLResponse
			require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &signed))
			require.NotEmpty(t, signed.SignedUrl)
			if tc.compressed {
				require.Contains(t, signed.SignedUrl, "DownloadArtifact")
				require.Equal(t, tc.payload, MakeRequest(t, NewRequest(t, "GET", signed.SignedUrl), http.StatusOK).Body.String())
				return
			}
			u, err := url.Parse(signed.SignedUrl)
			require.NoError(t, err)
			require.Equal(t, setting.Actions.ArtifactStorage.S3Config.Endpoint, u.Host)
			require.NotEmpty(t, u.Query().Get("X-Amz-Signature"))
			client := &http.Client{Timeout: 5 * time.Second}
			get, err := http.NewRequestWithContext(t.Context(), http.MethodGet, signed.SignedUrl, nil)
			require.NoError(t, err)
			download, err := client.Do(get)
			require.NoError(t, err)
			body, err := io.ReadAll(download.Body)
			require.NoError(t, err)
			require.NoError(t, download.Body.Close())
			require.Equal(t, http.StatusOK, download.StatusCode)
			require.Equal(t, tc.payload, string(body))
			get.Header.Set("Range", "bytes=2-6")
			download, err = client.Do(get)
			require.NoError(t, err)
			body, err = io.ReadAll(download.Body)
			require.NoError(t, err)
			require.NoError(t, download.Body.Close())
			require.Equal(t, http.StatusPartialContent, download.StatusCode)
			require.Equal(t, tc.payload[2:7], string(body))
		})
	}
}

func TestActionsArtifactV4AmbiguousAppendWithoutHash(t *testing.T) {
	defer prepareTestEnvActionsArtifacts(t)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	const name = "ambiguous-append"
	const data = "accepted data"
	signed := createTestArtifactV4(t, runID, jobID, token, name)
	parsed, err := url.Parse(signed)
	require.NoError(t, err)
	generation := parsed.Query().Get("generation")
	id, err := strconv.ParseInt(parsed.Query().Get("artifactID"), 10, 64)
	require.NoError(t, err)
	require.NotEmpty(t, generation)
	MakeRequest(t, NewRequestWithBody(t, "PUT", signed+"&comp=appendBlock", strings.NewReader(data)), http.StatusCreated)
	var paths []string
	require.NoError(t, storage.ActionsArtifacts.IterateObjects(generation, func(p string, _ storage.Object) error { paths = append(paths, p); return nil }))
	require.Len(t, paths, 1)
	require.Contains(t, paths[0], "/append-")
	// Simulate a second writer that lost its lease and left a distinct candidate
	// at the same offset. Its bytes must never be selected merely by list order.
	duplicate := fmt.Sprintf("%s/append-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa--%d-%d-0-%d.chunk", generation, runID, id, len(data)-1)
	_, err = storage.ActionsArtifacts.Save(duplicate, strings.NewReader(strings.Repeat("x", len(data))), int64(len(data)))
	require.NoError(t, err)
	finalize := func(status int) {
		MakeRequest(t, NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: name, Size: int64(len(data)), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token), status)
	}
	finalize(http.StatusInternalServerError)
	art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	require.Equal(t, actions_model.ArtifactStatusUploadPending, art.Status)
	require.NoError(t, storage.ActionsArtifacts.Delete(duplicate))
	finalize(http.StatusOK)
	art = unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	reader, err := actions_service.OpenArtifactReader(storage.ActionsArtifacts, art)
	require.NoError(t, err)
	actual, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, data, string(actual))
}

func TestActionsArtifactV4AzureRawPublicationImmutable(t *testing.T) {
	endpoint := os.Getenv("TEST_AZURESTORAGE_ENDPOINT")
	if endpoint == "" {
		t.Skip("isolated Azure emulator endpoint not configured")
	}
	defer prepareTestEnvActionsArtifacts(t)()
	cfg := &setting.Storage{Type: setting.AzureBlobStorageType, AzureBlobConfig: setting.AzureBlobStorageConfig{Endpoint: endpoint, AccountName: "devstoreaccount1", AccountKey: "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==", Container: "artifact-test-" + uuid.New().String(), ServeDirect: true}}
	st, err := storage.NewStorage(setting.AzureBlobStorageType, cfg)
	require.NoError(t, err)
	defer func() { require.NoError(t, storage.Clean(st)) }()
	defer test.MockVariableValue(&storage.ActionsArtifacts, st)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorage, cfg)()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	const runID, jobID, taskID int64 = 792, 193, 48
	token, err := actions_service.CreateAuthorizationToken(taskID, runID, jobID)
	require.NoError(t, err)
	const name = "azure-raw-immutable"
	const original = "accepted artifact"
	const changed = "changed artifact!"
	signed := createTestArtifactV4(t, runID, jobID, token, name)
	put := func(data string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, signed, strings.NewReader(data))
		require.NoError(t, err)
		req.Header.Set("x-ms-blob-type", "BlockBlob")
		response, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		require.Equal(t, http.StatusCreated, response.StatusCode)
	}
	put(original)
	sum := sha256.Sum256([]byte(original))
	req := NewRequestWithBody(t, "POST", "/twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact", toProtoJSON(&actions.FinalizeArtifactRequest{Name: name, Size: int64(len(original)), Hash: wrapperspb.String("sha256:" + hex.EncodeToString(sum[:])), WorkflowRunBackendId: strconv.FormatInt(runID, 10), WorkflowJobRunBackendId: strconv.FormatInt(jobID, 10)})).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusOK)
	id := listArtifactIDForRunV4(t, runID, jobID, token, name)
	art := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: id})
	require.False(t, art.IsZstdSeekable())
	put(changed)
	reader, err := actions_service.OpenArtifactReader(st, art)
	require.NoError(t, err)
	actual, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, original, string(actual), "signed upload URL must not mutate published bytes")
}
