// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

// GitHub Actions Artifacts V4 API Simple Description
//
// 1. Upload artifact
// 1.1. CreateArtifact
// Post: /twirp/github.actions.results.api.v1.ArtifactService/CreateArtifact
// Request:
// {
//     "workflow_run_backend_id": "21",
//     "workflow_job_run_backend_id": "49",
//     "name": "test",
//     "version": 4
// }
// Response:
// {
//     "ok": true,
//     "signedUploadUrl": "http://localhost:3000/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact?sig=mO7y35r4GyjN7fwg0DTv3-Fv1NDXD84KLEgLpoPOtDI=&expires=2024-01-23+21%3A48%3A37.20833956+%2B0100+CET&artifactName=test&taskID=75"
// }
// 1.2. Upload Zip Content to Blobstorage (unauthenticated request)
// PUT: http://localhost:3000/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact?sig=mO7y35r4GyjN7fwg0DTv3-Fv1NDXD84KLEgLpoPOtDI=&expires=2024-01-23+21%3A48%3A37.20833956+%2B0100+CET&artifactName=test&taskID=75&comp=block
// 1.3. Continue Upload Zip Content to Blobstorage (unauthenticated request), repeat until everything is uploaded
// PUT: http://localhost:3000/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact?sig=mO7y35r4GyjN7fwg0DTv3-Fv1NDXD84KLEgLpoPOtDI=&expires=2024-01-23+21%3A48%3A37.20833956+%2B0100+CET&artifactName=test&taskID=75&comp=appendBlock
// 1.4. BlockList xml payload to Blobstorage (unauthenticated request)
// Files of about 800MB are parallel in parallel and / or out of order, this file is needed to ensure the correct order
// PUT: http://localhost:3000/twirp/github.actions.results.api.v1.ArtifactService/UploadArtifact?sig=mO7y35r4GyjN7fwg0DTv3-Fv1NDXD84KLEgLpoPOtDI=&expires=2024-01-23+21%3A48%3A37.20833956+%2B0100+CET&artifactName=test&taskID=75&comp=blockList
// Request
// <?xml version="1.0" encoding="UTF-8" standalone="yes"?>
// <BlockList>
// 	<Latest>blockId1</Latest>
// 	<Latest>blockId2</Latest>
// </BlockList>
// 1.5. FinalizeArtifact
// Post: /twirp/github.actions.results.api.v1.ArtifactService/FinalizeArtifact
// Request
// {
//     "workflow_run_backend_id": "21",
//     "workflow_job_run_backend_id": "49",
//     "name": "test",
//     "size": "2097",
//     "hash": "sha256:b6325614d5649338b87215d9536b3c0477729b8638994c74cdefacb020a2cad4"
// }
// Response
// {
//     "ok": true,
//     "artifactId": "4"
// }
// 2. Download artifact
// 2.1. ListArtifacts and optionally filter by artifact exact name or id
// Post: /twirp/github.actions.results.api.v1.ArtifactService/ListArtifacts
// Request
// {
//     "workflow_run_backend_id": "21",
//     "workflow_job_run_backend_id": "49",
//     "name_filter": "test"
// }
// Response
// {
//     "artifacts": [
//         {
//             "workflowRunBackendId": "21",
//             "workflowJobRunBackendId": "49",
//             "databaseId": "4",
//             "name": "test",
//             "size": "2093",
//             "createdAt": "2024-01-23T00:13:28Z"
//         }
//     ]
// }
// 2.2. GetSignedArtifactURL get the URL to download the artifact zip file of a specific artifact
// Post: /twirp/github.actions.results.api.v1.ArtifactService/GetSignedArtifactURL
// Request
// {
//     "workflow_run_backend_id": "21",
//     "workflow_job_run_backend_id": "49",
//     "name": "test"
// }
// Response
// {
//     "signedUrl": "http://localhost:3000/twirp/github.actions.results.api.v1.ArtifactService/DownloadArtifact?sig=wHzFOwpF-6220-5CA0CIRmAX9VbiTC2Mji89UOqo1E8=&expires=2024-01-23+21%3A51%3A56.872846295+%2B0100+CET&artifactName=test&taskID=76"
// }
// 2.3. Download Zip from Blobstorage (unauthenticated request)
// GET: http://localhost:3000/twirp/github.actions.results.api.v1.ArtifactService/DownloadArtifact?sig=wHzFOwpF-6220-5CA0CIRmAX9VbiTC2Mji89UOqo1E8=&expires=2024-01-23+21%3A51%3A56.872846295+%2B0100+CET&artifactName=test&taskID=76

import (
	"context"
	"crypto/hmac"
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
	"path"
	"strconv"
	"strings"
	"time"
	"uuid"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/actions"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
	"xorm.io/builder"
)

const ArtifactV4RouteBase = "/twirp/github.actions.results.api.v1.ArtifactService"

type artifactV4Routes struct {
	prefix string
	fs     storage.ObjectStorage
}

func ArtifactV4Contexter() func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(resp http.ResponseWriter, req *http.Request) {
			ctx := newArtifactContext(resp, req)
			next.ServeHTTP(ctx.Resp, ctx.Req)
		})
	}
}

func ArtifactsV4Routes(prefix string) *web.Router {
	m := web.NewRouter()

	r := artifactV4Routes{
		prefix: prefix,
		fs:     storage.ActionsArtifacts,
	}

	m.Group("", func() {
		m.Post("CreateArtifact", r.createArtifact)
		m.Post("FinalizeArtifact", r.finalizeArtifact)
		m.Post("ListArtifacts", r.listArtifacts)
		m.Post("GetSignedArtifactURL", r.getSignedArtifactURL)
		m.Post("DeleteArtifact", r.deleteArtifact)
	}, ArtifactContexter())
	m.Group("", func() {
		m.Put("UploadArtifact", r.uploadArtifact)
		m.Get("DownloadArtifact", r.downloadArtifact)
	}, ArtifactV4Contexter())

	return m
}

func (r *artifactV4Routes) buildSignature(endpoint, expires, artifactName string, taskID, artifactID int64, generation string) []byte {
	vals := []string{endpoint, expires, artifactName, strconv.FormatInt(taskID, 10), strconv.FormatInt(artifactID, 10)}
	if generation != "" {
		vals = append(vals, generation)
	}
	return actions_module.BuildSignature("v4", vals...)
}

func (r *artifactV4Routes) buildArtifactURL(ctx *ArtifactContext, endpoint, artifactName string, taskID, artifactID int64, generation string) string {
	expires := time.Now().Add(60 * time.Minute).Format("2006-01-02 15:04:05.999999999 -0700 MST")
	uploadURL := strings.TrimSuffix(httplib.GuessCurrentAppURL(ctx), "/") + strings.TrimSuffix(r.prefix, "/") +
		"/" + endpoint +
		"?sig=" + base64.RawURLEncoding.EncodeToString(r.buildSignature(endpoint, expires, artifactName, taskID, artifactID, generation)) +
		"&expires=" + url.QueryEscape(expires) +
		"&artifactName=" + url.QueryEscape(artifactName) +
		"&taskID=" + strconv.FormatInt(taskID, 10) +
		"&artifactID=" + strconv.FormatInt(artifactID, 10)
	if generation != "" {
		uploadURL += "&generation=" + url.QueryEscape(generation)
	}
	return uploadURL
}

func makeBlockFilenameV4(runID, artifactID, size int64, blockID string) string {
	sizeInName := max(size, 0) // do not use "-1" in filename
	return fmt.Sprintf("block-%d-%d-%d-%s", runID, artifactID, sizeInName, base64.URLEncoding.EncodeToString([]byte(blockID)))
}

var errSkipChunkFile = errors.New("skip this chunk file")

func parseChunkFileItemV4(st storage.ObjectStorage, artifactID int64, fpath string) (*chunkFileItem, error) {
	baseName := path.Base(fpath)
	if !strings.HasPrefix(baseName, "block-") {
		return nil, errSkipChunkFile
	}
	var item chunkFileItem
	var unusedRunID int64
	var b64chunkName string
	_, err := fmt.Sscanf(baseName, "block-%d-%d-%d-%s", &unusedRunID, &item.ArtifactID, &item.Size, &b64chunkName)
	if err != nil {
		return nil, err
	}
	if item.ArtifactID != artifactID {
		return nil, errSkipChunkFile
	}
	chunkName, err := base64.URLEncoding.DecodeString(b64chunkName)
	if err != nil {
		return nil, err
	}
	item.ChunkName = string(chunkName)
	item.Path = fpath
	if item.Size <= 0 {
		fi, err := st.Stat(item.Path)
		if err != nil {
			return nil, err
		}
		item.Size = fi.Size()
	}
	return &item, nil
}

func (r *artifactV4Routes) verifySignature(ctx *ArtifactContext, endp string) (*actions_model.ActionTask, string, bool) {
	rawTaskID := ctx.Req.URL.Query().Get("taskID")
	rawArtifactID := ctx.Req.URL.Query().Get("artifactID")
	sig := ctx.Req.URL.Query().Get("sig")
	expires := ctx.Req.URL.Query().Get("expires")
	artifactName := ctx.Req.URL.Query().Get("artifactName")
	dsig, errSig := base64.RawURLEncoding.DecodeString(sig)
	taskID, errTask := strconv.ParseInt(rawTaskID, 10, 64)
	artifactID, errArtifactID := strconv.ParseInt(rawArtifactID, 10, 64)
	err := errors.Join(errSig, errTask, errArtifactID)
	if err != nil {
		log.Error("Error decoding signature values: %v", err)
		ctx.HTTPError(http.StatusBadRequest, "Error decoding signature values")
		return nil, "", false
	}
	expecedsig := r.buildSignature(endp, expires, artifactName, taskID, artifactID, ctx.Req.URL.Query().Get("generation"))
	if !hmac.Equal(dsig, expecedsig) {
		log.Error("Error unauthorized")
		ctx.HTTPError(http.StatusUnauthorized, "Error unauthorized")
		return nil, "", false
	}
	t, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", expires)
	if err != nil || t.Before(time.Now()) {
		log.Error("Error link expired")
		ctx.HTTPError(http.StatusUnauthorized, "Error link expired")
		return nil, "", false
	}
	task, err := actions_model.GetTaskByID(ctx, taskID)
	if err != nil {
		log.Error("Error runner api getting task by ID: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error runner api getting task by ID")
		return nil, "", false
	}
	if task.Status != actions_model.StatusRunning {
		log.Error("Error runner api getting task: task is not running")
		ctx.HTTPError(http.StatusInternalServerError, "Error runner api getting task: task is not running")
		return nil, "", false
	}
	if err := task.LoadJob(ctx); err != nil {
		log.Error("Error runner api getting job: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error runner api getting job")
		return nil, "", false
	}
	return task, artifactName, true
}

// getOwnAttemptArtifactByName resolves an artifact of the given attempt whatever its status,
// since upload and finalize work on the pending row they just created.
func (r *artifactV4Routes) getOwnAttemptArtifactByName(ctx *ArtifactContext, runID, runAttemptID int64, name string) (*actions_model.ActionArtifact, error) {
	return r.findArtifactByName(ctx, runID, []int64{runAttemptID}, name, nil)
}

// getDownloadableArtifactByName resolves the newest artifact with the given name within the attempts whose content can still be served,
// so a pending, deleted or expired row of a newer attempt does not shadow the confirmed copy inherited from an older one.
func (r *artifactV4Routes) getDownloadableArtifactByName(ctx *ArtifactContext, runID int64, runAttemptIDs []int64, name string) (*actions_model.ActionArtifact, error) {
	return r.findArtifactByName(ctx, runID, runAttemptIDs, name, builder.Eq{"status": actions_model.ArtifactStatusUploadConfirmed})
}

func (r *artifactV4Routes) findArtifactByName(ctx *ArtifactContext, runID int64, runAttemptIDs []int64, name string, extraCond builder.Cond) (*actions_model.ActionArtifact, error) {
	cond := builder.NewCond().
		And(builder.Eq{"run_id": runID, "artifact_name": name}, builder.Like{"content_encoding", "%/%"}).
		And(builder.In("run_attempt_id", runAttemptIDs))
	if extraCond != nil {
		cond = cond.And(extraCond)
	}

	var art actions_model.ActionArtifact
	has, err := db.GetEngine(ctx).Where(cond).OrderBy("run_attempt_id DESC, id DESC").Get(&art)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, util.ErrNotExist
	}
	return &art, nil
}

// maxProtobufBodySize caps the Twirp request body size accepted by parseProtobufBody.
// These requests only ever carry a handful of small scalar fields (run IDs, artifact
// names, etc.), so this is far above any legitimate payload while still bounding memory use.
const maxProtobufBodySize = 1024 * 1024 // 1 MiB

func (r *artifactV4Routes) parseProtobufBody(ctx *ArtifactContext, req protoreflect.ProtoMessage) bool {
	body, err := io.ReadAll(io.LimitReader(ctx.Req.Body, maxProtobufBodySize+1))
	if err != nil {
		log.Error("Error decode request body: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error decode request body")
		return false
	}
	if len(body) > maxProtobufBodySize {
		ctx.HTTPError(http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	err = protojson.Unmarshal(body, req)
	if err != nil {
		log.Error("Error decode request body: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error decode request body")
		return false
	}
	return true
}

func (r *artifactV4Routes) sendProtobufBody(ctx *ArtifactContext, req protoreflect.ProtoMessage) {
	resp, err := protojson.Marshal(req)
	if err != nil {
		log.Error("Error encode response body: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error encode response body")
		return
	}
	ctx.Resp.Header().Set("Content-Type", "application/json;charset=utf-8")
	ctx.Resp.WriteHeader(http.StatusOK)
	_, _ = ctx.Resp.Write(resp)
}

func (r *artifactV4Routes) createArtifact(ctx *ArtifactContext) {
	var req CreateArtifactRequest

	if ok := r.parseProtobufBody(ctx, &req); !ok {
		return
	}
	_, _, ok := validateRunIDV4(ctx, req.WorkflowRunBackendId)
	if !ok {
		return
	}

	artifactName := req.Name

	var expiry optional.Option[timeutil.TimeStamp]
	if req.ExpiresAt != nil {
		expiry = optional.Some(timeutil.TimeStamp(req.ExpiresAt.AsTime().Unix()))
	}
	encoding := req.GetMimeType().GetValue()
	// Validate media type
	if encoding != "" {
		encoding, _, _ = mime.ParseMediaType(encoding)
	}
	fileName := artifactName
	if !strings.Contains(encoding, "/") || strings.EqualFold(encoding, actions_model.ContentTypeZip) && !strings.HasSuffix(fileName, ".zip") {
		encoding = actions_model.ContentTypeZip
		fileName = artifactName + ".zip"
	}
	// create or get artifact with name and path
	artifact, err := actions_model.CreateArtifact(ctx, ctx.ActionTask, artifactName, fileName, expiry)
	if err != nil {
		log.Error("Error create or get artifact: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error create or get artifact")
		return
	}
	oldStatus, oldPath := artifact.Status, artifact.StoragePath
	artifact.ContentEncodingOrType = encoding
	artifact.StorageEncoding = actions_model.StorageEncodingNone
	artifact.FileSize = 0
	artifact.FileCompressedSize = 0

	var respData CreateArtifactResponse

	if setting.Actions.ArtifactStorage.ServeDirect() && setting.Actions.ArtifactStorage.Type == setting.AzureBlobStorageType {
		storagePath := actions_model.ArtifactDirectUploadPrefix + strings.TrimPrefix(newV4UploadGeneration(artifact), v4GenerationPrefix) + "/artifact.chunk"
		artifact.StoragePath = storagePath
		artifact.Status = actions_model.ArtifactStatusUploadPending
		u, err := storage.ActionsArtifacts.ServeDirectURL(artifact.StoragePath, artifact.ArtifactPath, http.MethodPut, nil)
		if err != nil {
			log.Error("Error ServeDirectURL: %v", err)
			ctx.HTTPError(http.StatusInternalServerError, "Error ServeDirectURL")
			return
		}
		respData = CreateArtifactResponse{
			Ok:              true,
			SignedUploadUrl: u.String(),
		}
	} else {
		artifact.StoragePath = newV4UploadGeneration(artifact)
		artifact.Status = actions_model.ArtifactStatusUploadPending
		respData = CreateArtifactResponse{
			Ok:              true,
			SignedUploadUrl: r.buildArtifactURL(ctx, "UploadArtifact", artifactName, ctx.ActionTask.ID, artifact.ID, artifact.StoragePath),
		}
	}

	cols := []string{"content_encoding", "storage_encoding", "file_size", "file_compressed_size", "storage_path", "status"}
	if artifact.StoragePath != oldPath {
		err = actions_model.PublishArtifact(ctx, artifact, oldStatus, oldPath, cols...)
	} else {
		err = actions_model.UpdateArtifact(ctx, artifact, cols...)
	}
	if err != nil {
		log.Error("Error UpdateArtifactByID: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error UpdateArtifactByID")
		return
	}

	// A replacement must first acquire the database pointer. Deleting the old
	// object earlier can destroy a competing successful finalization.
	if oldPath != "" && oldPath != artifact.StoragePath && !strings.HasPrefix(oldPath, v4GenerationPrefix) {
		if err := storage.ActionsArtifacts.Delete(oldPath); err != nil {
			log.Warn("Error deleting superseded upload %s: %v", oldPath, err)
		}
	}
	r.sendProtobufBody(ctx, &respData)
}

// Append uploads use the current file size as the next offset, so they must
// serialize with other appends and finalization. The configured global locker
// coordinates instances when a shared Redis locker is configured.
func lockArtifactAppend(ctx context.Context, id int64) (globallock.ReleaseFunc, error) {
	return globallock.Lock(ctx, actions_model.ArtifactAppendLockKey(id))
}

func (r *artifactV4Routes) uploadArtifact(ctx *ArtifactContext) {
	task, artifactName, ok := r.verifySignature(ctx, "UploadArtifact")
	if !ok {
		return
	}

	artifact, err := r.getOwnAttemptArtifactByName(ctx, task.Job.RunID, task.Job.RunAttemptID, artifactName)
	if err != nil {
		ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
		return
	}
	if artifact.Status != actions_model.ArtifactStatusUploadPending || strconv.FormatInt(artifact.ID, 10) != ctx.Req.URL.Query().Get("artifactID") || v4UploadGeneration(artifact) != ctx.Req.URL.Query().Get("generation") {
		ctx.HTTPError(http.StatusConflict, "Upload generation is no longer active")
		return
	}
	comp := ctx.Req.URL.Query().Get("comp")
	switch comp {
	case "block", "appendBlock":
		blockID := ctx.Req.URL.Query().Get("blockid")
		if blockID == "" {
			release, err := lockArtifactAppend(ctx, artifact.ID)
			if err != nil {
				ctx.HTTPError(http.StatusInternalServerError, "Error locking artifact upload")
				return
			}
			defer release()
			// Another append may have advanced the offset while this request waited.
			artifact, err = r.getOwnAttemptArtifactByName(ctx, task.Job.RunID, task.Job.RunAttemptID, artifactName)
			if err != nil {
				ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
				return
			}
			if artifact.Status != actions_model.ArtifactStatusUploadPending || strconv.FormatInt(artifact.ID, 10) != ctx.Req.URL.Query().Get("artifactID") || v4UploadGeneration(artifact) != ctx.Req.URL.Query().Get("generation") {
				ctx.HTTPError(http.StatusConflict, "Upload generation is no longer active")
				return
			}
			observed := *artifact
			uploadedLength, candidatePath, err := appendUploadChunkV3(r.fs, ctx, artifact, artifact.RunID, artifact.FileSize)
			if err != nil {
				log.Error("Error appending chunk %v", err)
				ctx.HTTPError(http.StatusInternalServerError, "Error appending Chunk")
				return
			}
			artifact.FileCompressedSize += uploadedLength
			artifact.FileSize += uploadedLength
			if err := actions_model.PublishArtifactIfUnchanged(ctx, artifact, &observed, "file_size", "file_compressed_size"); err != nil {
				if errors.Is(err, actions_model.ErrArtifactPublicationConflict) && v4UploadGeneration(&observed) != "" {
					// Only this request's immutable candidate is safe to delete.
					if err := r.fs.Delete(candidatePath); err != nil {
						log.Warn("Failed to delete rejected append candidate: %v", err)
					}
					ctx.HTTPError(http.StatusConflict, "Append offset changed")
					return
				}
				log.Error("Error UpdateArtifactByID: %v", err)
				ctx.HTTPError(http.StatusInternalServerError, "Error UpdateArtifactByID")
				return
			}
		} else {
			blockFilename := makeBlockFilenameV4(task.Job.RunID, artifact.ID, ctx.Req.ContentLength, blockID)
			_, err := r.fs.Save(fmt.Sprintf("%s/%s", v4ChunkDir(artifact), blockFilename), ctx.Req.Body, ctx.Req.ContentLength)
			if err != nil {
				log.Error("Error uploading block blob %v", err)
				ctx.HTTPError(http.StatusInternalServerError, "Error uploading block blob")
				return
			}
		}
		ctx.JSON(http.StatusCreated, "appended")
	case "blocklist":
		_, err := r.fs.Save(v4BlockListPath(artifact), ctx.Req.Body, -1)
		if err != nil {
			log.Error("Error uploading blocklist %v", err)
			ctx.HTTPError(http.StatusInternalServerError, "Error uploading blocklist")
			return
		}
		ctx.JSON(http.StatusCreated, "created")
	}
}

type BlockList struct {
	Latest []string `xml:"Latest"`
}

func v4BlockListPath(artifact *actions_model.ActionArtifact) string {
	return fmt.Sprintf("%s/%d-%d-blocklist", v4ChunkDir(artifact), artifact.RunID, artifact.ID)
}

func (r *artifactV4Routes) readBlockList(artifact *actions_model.ActionArtifact) (*BlockList, error) {
	blockListName := v4BlockListPath(artifact)
	s, err := r.fs.Open(blockListName)
	if err != nil {
		return nil, err
	}

	xdec := xml.NewDecoder(s)
	blockList := &BlockList{}
	err = xdec.Decode(blockList)

	_ = s.Close()

	if err != nil {
		return nil, err
	}
	return blockList, nil
}

func (r *artifactV4Routes) finalizeArtifact(ctx *ArtifactContext) {
	var req FinalizeArtifactRequest

	if ok := r.parseProtobufBody(ctx, &req); !ok {
		return
	}
	_, runID, ok := validateRunIDV4(ctx, req.WorkflowRunBackendId)
	if !ok {
		return
	}

	// get artifact by name
	artifact, err := r.getOwnAttemptArtifactByName(ctx, runID, ctx.ActionTask.Job.RunAttemptID, req.Name)
	if err != nil {
		log.Error("Error artifact not found: %v", err)
		ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
		return
	}

	observedID, observedPath := artifact.ID, artifact.StoragePath
	release, err := lockArtifactAppend(ctx, observedID)
	if err != nil {
		ctx.HTTPError(http.StatusInternalServerError, "Error locking artifact finalization")
		return
	}
	defer release()
	artifact, err = r.getOwnAttemptArtifactByName(ctx, runID, ctx.ActionTask.Job.RunAttemptID, req.Name)
	if err != nil {
		ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
		return
	}
	if artifact.ID != observedID || (artifact.Status == actions_model.ArtifactStatusUploadPending && artifact.StoragePath != observedPath) {
		ctx.HTTPError(http.StatusConflict, "Upload generation is no longer active")
		return
	}
	if artifact.Status == actions_model.ArtifactStatusUploadConfirmed {
		// A lost response must not recompress or reopen deleted upload chunks.
		if err := verifyFinalizedArtifact(ctx, artifact, &req); err != nil {
			ctx.HTTPError(http.StatusConflict, "Artifact already finalized with different content")
			return
		}
		r.sendProtobufBody(ctx, &FinalizeArtifactResponse{Ok: true, ArtifactId: artifact.ID})
		return
	}
	if artifact.Status != actions_model.ArtifactStatusUploadPending {
		ctx.HTTPError(http.StatusConflict, "Artifact is not pending upload")
		return
	}
	if setting.Actions.ArtifactStorage.ServeDirect() && setting.Actions.ArtifactStorage.Type == setting.AzureBlobStorageType {
		r.finalizeAzureServeDirect(ctx, &req, artifact)
	} else {
		r.finalizeDefaultArtifact(ctx, &req, artifact)
	}

	// Return on finalize error
	if ctx.Written() {
		return
	}

	respData := FinalizeArtifactResponse{
		Ok:         true,
		ArtifactId: artifact.ID,
	}
	r.sendProtobufBody(ctx, &respData)
}

// verifyFinalizedArtifact validates a retry against the published representation, without re-encoding it.
func verifyFinalizedArtifact(ctx *ArtifactContext, art *actions_model.ActionArtifact, req *FinalizeArtifactRequest) error {
	if req.Size != art.FileSize {
		return errors.New("size mismatch")
	}
	checksum := req.GetHash().GetValue()
	if checksum == "" {
		return nil
	}
	obj, err := actions.OpenArtifactReader(storage.ActionsArtifacts, art)
	if err != nil {
		return err
	}
	defer obj.Close()
	h := sha256.New()
	n, err := io.Copy(h, obj)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if n != art.FileSize || checksum != "sha256:"+hex.EncodeToString(h.Sum(nil)) {
		return errors.New("checksum mismatch")
	}
	return nil
}

func (r *artifactV4Routes) finalizeDefaultArtifact(ctx *ArtifactContext, req *FinalizeArtifactRequest, artifact *actions_model.ActionArtifact) {
	observed := *artifact
	blockListName := v4BlockListPath(artifact)
	blockList, blockListErr := r.readBlockList(artifact)
	chunks, err := listOrderedChunksForArtifact(r.fs, artifact, blockList)
	if err != nil {
		log.Error("Error list chunks: %v", errors.Join(blockListErr, err))
		ctx.HTTPError(http.StatusInternalServerError, "Error list chunks")
		return
	}
	artifact.FileSize = chunks[len(chunks)-1].End + 1
	artifact.FileCompressedSize = chunks[len(chunks)-1].End + 1

	if req.Size != artifact.FileSize {
		log.Error("Error merge chunks size mismatch")
		ctx.HTTPError(http.StatusInternalServerError, "Error merge chunks size mismatch")
		return
	}

	if err := mergeAndPublishArtifactWithUpdate(ctx, chunks, r.fs, artifact, req.GetHash().GetValue(), func() error {
		return actions_model.PublishFinalizedArtifactIfUnchanged(ctx, artifact, &observed, "storage_path", "status", "file_size", "file_compressed_size", "storage_encoding")
	}); err != nil {
		log.Error("Error merging and publishing artifact: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error merge chunks")
		return
	}
	if blockList != nil {
		if err := r.fs.Delete(blockListName); err != nil {
			log.Warn("Failed to delete blockList %s: %v", blockListName, err)
		}
	}
}

func (r *artifactV4Routes) finalizeAzureServeDirect(ctx *ArtifactContext, req *FinalizeArtifactRequest, artifact *actions_model.ActionArtifact) {
	st := storage.ActionsArtifacts
	old := *artifact
	candidate := old
	candidate.FileSize = req.Size
	candidate.FileCompressedSize = req.Size
	candidate.StorageEncoding = actions_model.StorageEncodingNone
	checksum := req.GetHash().GetValue()
	if !strings.HasPrefix(checksum, "sha256:") {
		checksum = ""
	}
	compRes, err := prepareAzureArtifactCandidate(ctx, st, &candidate, checksum)
	if err != nil {
		log.Error("Error preparing uploaded artifact: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error preparing uploaded artifact")
		return
	}
	candidate.Status = actions_model.ArtifactStatusUploadConfirmed
	if err := ctx.Err(); err != nil {
		if compRes.NewPath != "" {
			_ = st.Delete(compRes.NewPath)
		}
		ctx.HTTPError(http.StatusInternalServerError, "Artifact finalization cancelled")
		return
	}
	if err := actions_model.PublishFinalizedArtifact(ctx, &candidate, actions_model.ArtifactStatusUploadPending, old.StoragePath,
		"storage_path", "file_size", "file_compressed_size", "storage_encoding", "status"); err != nil {
		if compRes.NewPath != "" && errors.Is(err, actions_model.ErrArtifactPublicationConflict) {
			_ = st.Delete(compRes.NewPath)
		}
		log.Error("Error UpdateArtifactByID: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "Error UpdateArtifactByID")
		return
	}
	*artifact = candidate
	if compRes.NewPath != "" {
		if err := st.Delete(compRes.OldPath); err != nil {
			log.Warn("Error deleting uncompressed artifact %s: %v", compRes.OldPath, err)
		}
	}
}

// prepareAzureArtifactCandidate hashes the original as it is compressed. A successful
// compressed candidate therefore requires no separate full read of the uploaded blob.
// On skip or failure snapshot the writable source to a private object before publication.
func prepareAzureArtifactCandidate(ctx context.Context, st storage.ObjectStorage, art *actions_model.ActionArtifact, checksum string) (*actions.CompressArtifactResult, error) {
	if art.FileSize < 0 {
		return nil, errors.New("negative artifact size")
	}
	info, err := st.Stat(art.StoragePath)
	if err != nil {
		return nil, err
	}
	if info.Size() != art.FileSize {
		return nil, errors.New("artifact upload size mismatch")
	}
	source := art.StoragePath
	target := *art
	destination := generateArtifactStoragePath(art)
	if tail, ok := strings.CutPrefix(source, actions_model.ArtifactDirectUploadPrefix); ok {
		generation, ok := strings.CutSuffix(tail, "/artifact.chunk")
		if !ok {
			return nil, errors.New("invalid direct upload path")
		}
		attempt := generation + "/" + uuid.New().String()
		marker := actions_model.ArtifactDirectPublicationMarkerPrefix + attempt
		if _, err := st.Save(marker, strings.NewReader("1"), 1); err != nil {
			return nil, fmt.Errorf("record direct artifact publication: %w", err)
		}
		destination = actions_model.ArtifactDirectPublicationObjectPrefix + attempt + "/artifact.chunk"
	}
	target.StoragePath = destination
	res, err := actions.CompressArtifactFromReader(ctx, st, &target, setting.Actions.ArtifactStorageCompression, func() (io.ReadCloser, error) { return st.Open(source) }, checksum)
	if err != nil {
		log.Warn("Artifact compression failed, verifying original representation: %v", err)
	}
	if res != nil && res.Compressed {
		res.OldPath = source
		art.StoragePath = res.NewPath
		art.FileCompressedSize = res.StoredSize
		art.StorageEncoding = res.Encoding
		return res, nil
	}
	// The signed PUT URL can remain valid after finalization. Never publish its
	// writable object, even when compression is disabled or not beneficial.
	if err := actions.CopyVerifiedArtifact(ctx, st, art, destination, checksum); err != nil {
		return nil, err
	}
	art.StoragePath = destination
	return &actions.CompressArtifactResult{OldPath: source, NewPath: destination, StoredSize: art.FileSize, Encoding: actions_model.StorageEncodingNone}, nil
}

func (r *artifactV4Routes) listArtifacts(ctx *ArtifactContext) {
	var req ListArtifactsRequest

	if ok := r.parseProtobufBody(ctx, &req); !ok {
		return
	}
	task, runID, ok := validateRunIDV4(ctx, req.WorkflowRunBackendId)
	if !ok {
		return
	}
	attemptIDs, ok := readableArtifactAttemptIDs(ctx, task)
	if !ok {
		return
	}

	artifacts, err := actions_model.FindReadableArtifacts(ctx, actions_model.FindArtifactsOptions{
		RunID:                runID,
		RunAttemptIDs:        attemptIDs,
		Status:               actions_model.ArtifactStatusUploadConfirmed,
		FinalizedArtifactsV4: true,
	})
	if err != nil {
		log.Error("Error getting artifacts: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, err.Error())
		return
	}

	list := []*ListArtifactsResponse_MonolithArtifact{}

	// both filters pick from what this attempt may read, so they run after the shadowed artifacts are gone:
	// a shadowed artifact is not downloadable either, GetSignedArtifactURL resolves by name
	table := map[string]*ListArtifactsResponse_MonolithArtifact{}
	for _, artifact := range artifacts {
		if _, ok := table[artifact.ArtifactName]; ok || req.IdFilter != nil && artifact.ID != req.IdFilter.Value || req.NameFilter != nil && artifact.ArtifactName != req.NameFilter.Value {
			table[artifact.ArtifactName] = nil
			continue
		}

		table[artifact.ArtifactName] = &ListArtifactsResponse_MonolithArtifact{
			Name:                    artifact.ArtifactName,
			CreatedAt:               timestamppb.New(artifact.CreatedUnix.AsTime()),
			DatabaseId:              artifact.ID,
			WorkflowRunBackendId:    req.WorkflowRunBackendId,
			WorkflowJobRunBackendId: req.WorkflowJobRunBackendId,
			Size:                    artifact.FileSize,
		}
	}
	for _, artifact := range artifacts {
		if item := table[artifact.ArtifactName]; item != nil {
			list = append(list, item)
			delete(table, artifact.ArtifactName)
		}
	}

	respData := ListArtifactsResponse{
		Artifacts: list,
	}
	r.sendProtobufBody(ctx, &respData)
}

func (r *artifactV4Routes) getSignedArtifactURL(ctx *ArtifactContext) {
	var req GetSignedArtifactURLRequest

	if ok := r.parseProtobufBody(ctx, &req); !ok {
		return
	}
	task, runID, ok := validateRunIDV4(ctx, req.WorkflowRunBackendId)
	if !ok {
		return
	}
	attemptIDs, ok := readableArtifactAttemptIDs(ctx, task)
	if !ok {
		return
	}

	artifactName := req.Name

	// get artifact by name
	artifact, err := r.getDownloadableArtifactByName(ctx, runID, attemptIDs, artifactName)
	if err != nil {
		log.Error("Error artifact not found: %v", err)
		ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
		return
	}

	respData := GetSignedArtifactURLResponse{}

	if setting.Actions.ArtifactStorage.ServeDirect() {
		// DO NOT USE the http POST method coming from the getSignedArtifactURL endpoint
		u, err := actions.GetArtifactV4ServeDirectURL(artifact, http.MethodGet)
		if err == nil {
			respData.SignedUrl = u
		}
	}
	if respData.SignedUrl == "" {
		respData.SignedUrl = r.buildArtifactURL(ctx, "DownloadArtifact", artifactName, ctx.ActionTask.ID, artifact.ID, "")
	}
	r.sendProtobufBody(ctx, &respData)
}

func (r *artifactV4Routes) downloadArtifact(ctx *ArtifactContext) {
	task, artifactName, ok := r.verifySignature(ctx, "DownloadArtifact")
	if !ok {
		return
	}
	attemptIDs, ok := readableArtifactAttemptIDs(ctx, task)
	if !ok {
		return
	}

	// get artifact by name
	artifact, err := r.getDownloadableArtifactByName(ctx, task.Job.RunID, attemptIDs, artifactName)
	if err != nil {
		log.Error("Error artifact not found: %v", err)
		ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
		return
	}

	err = actions.DownloadArtifactV4ReadStorage(ctx.Base, artifact)
	if err != nil {
		log.Error("Error serve artifact: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "failed to download artifact")
	}
}

func (r *artifactV4Routes) deleteArtifact(ctx *ArtifactContext) {
	var req DeleteArtifactRequest

	if ok := r.parseProtobufBody(ctx, &req); !ok {
		return
	}
	_, runID, ok := validateRunIDV4(ctx, req.WorkflowRunBackendId)
	if !ok {
		return
	}

	// get artifact by name
	artifact, err := r.getOwnAttemptArtifactByName(ctx, runID, ctx.ActionTask.Job.RunAttemptID, req.Name)
	if err != nil {
		log.Error("Error artifact not found: %v", err)
		ctx.HTTPError(http.StatusNotFound, "Error artifact not found")
		return
	}

	err = actions_model.SetArtifactNeedDeleteByRunAttempt(ctx, runID, ctx.ActionTask.Job.RunAttemptID, req.Name)
	if err != nil {
		log.Error("Error deleting artifacts: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, err.Error())
		return
	}

	respData := DeleteArtifactResponse{
		Ok:         true,
		ArtifactId: artifact.ID,
	}
	r.sendProtobufBody(ctx, &respData)
}
