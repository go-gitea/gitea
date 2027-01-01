// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	stdCtx "context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	auth_model "gitea.dev/models/auth"
	git_model "gitea.dev/models/git"
	perm_model "gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/auth/httpauth"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/json"
	"gitea.dev/modules/jsonlimit"
	lfs_module "gitea.dev/modules/lfs"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"

	"github.com/golang-jwt/jwt/v5"
)

// requestContext contain variables from the HTTP request.
type requestContext struct {
	User          string
	Repo          string
	Authorization string
	RepoGitURL    string
}

// Claims is a JWT Token Claims
type Claims struct {
	RepoID          int64
	Op              string
	UserID          int64
	UserExtDoerData string
	jwt.RegisteredClaims
}

type AuthTokenOptions struct {
	Op              string
	UserID          int64
	UserExtDoerData string
	RepoID          int64
}

func GetLFSAuthTokenWithBearer(opts AuthTokenOptions) (string, error) {
	now := time.Now()
	claims := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(setting.LFS.HTTPAuthExpiry)),
			NotBefore: jwt.NewNumericDate(now),
		},
		RepoID:          opts.RepoID,
		Op:              opts.Op,
		UserID:          opts.UserID,
		UserExtDoerData: opts.UserExtDoerData,
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)

	// Sign and get the complete encoded token as a string using the secret
	tokenString, err := token.SignedString(setting.LFS.JWTSecretBytes)
	if err != nil {
		return "", fmt.Errorf("failed to sign LFS JWT token: %w", err)
	}
	return "Bearer " + tokenString, nil
}

// DownloadLink builds a URL to download the object.
func (rc *requestContext) DownloadLink(p lfs_module.Pointer) string {
	return rc.RepoGitURL + "/info/lfs/objects/" + url.PathEscape(p.Oid)
}

// UploadLink builds a URL to upload the object.
func (rc *requestContext) UploadLink(p lfs_module.Pointer) string {
	return rc.RepoGitURL + "/info/lfs/objects/" + url.PathEscape(p.Oid) + "/" + strconv.FormatInt(p.Size, 10)
}

// VerifyLink builds a URL for verifying the object.
func (rc *requestContext) VerifyLink(p lfs_module.Pointer) string {
	return rc.RepoGitURL + "/info/lfs/verify"
}

// CheckAcceptMediaType checks if the client accepts the LFS media type.
func CheckAcceptMediaType(ctx *context.Context) {
	mediaParts := strings.Split(ctx.Req.Header.Get("Accept"), ";")

	if mediaParts[0] != lfs_module.MediaType {
		log.Trace("Calling a LFS method without accepting the correct media type: %s", lfs_module.MediaType)
		writeStatus(ctx, http.StatusUnsupportedMediaType)
		return
	}
}

// DownloadHandler gets the content from the content store
func DownloadHandler(ctx *context.Context) {
	rc := getRequestContext(ctx)
	p := lfs_module.Pointer{Oid: ctx.PathParam("oid")}

	meta := getAuthenticatedMeta(ctx, rc, p, perm_model.AccessModeRead)
	if meta == nil {
		return
	}

	var downloadFilename string
	if filename := ctx.PathParam("filename"); len(filename) > 0 {
		if decodedFilename, err := base64.RawURLEncoding.DecodeString(filename); err == nil {
			downloadFilename = string(decodedFilename)
		}
	}

	// The internal API client would forward the internal token to the redirect target
	if setting.LFS.Storage.ServeDirect() && !context.IsPrivateRequest(ctx) {
		// If we have a signed url (S3, object storage, blob storage), redirect to this directly.
		// The client re-sends any "Range" header to the object storage, which supports it natively.
		u, err := storage.LFS.ServeDirectURL(meta.RelativePath(), util.IfZero(downloadFilename, meta.Oid), ctx.Req.Method, nil)
		if u != nil && err == nil {
			ctx.Redirect(u.String())
			return
		}
	}

	// Support resume download using Range header
	fromByte, contentLength, statusCode := httplib.EvaluateRange(ctx.Req, ctx.Resp, meta.Size)
	switch statusCode {
	case http.StatusRequestedRangeNotSatisfiable:
		writeStatus(ctx, statusCode)
		return
	case http.StatusPartialContent:
		ctx.AppendAccessControlExposeHeaders("Content-Range")
	}

	contentStore := lfs_module.NewContentStore()
	content, err := contentStore.Get(meta.Pointer)
	if err != nil {
		writeStatus(ctx, http.StatusNotFound)
		return
	}
	defer content.Close()

	if fromByte > 0 {
		_, err = content.Seek(fromByte, io.SeekStart)
		if err != nil {
			log.Error("Whilst trying to read LFS OID[%s]: Unable to seek to %d Error: %v", meta.Oid, fromByte, err)
			writeStatus(ctx, http.StatusInternalServerError)
			return
		}
	}

	contentLengthStr := strconv.FormatInt(contentLength, 10)
	ctx.Resp.Header().Set("Content-Length", contentLengthStr)
	ctx.Resp.Header().Set("X-Gitea-LFS-Content-Length", contentLengthStr) // we need this header to make sure it won't be affected by reverse proxy or compression
	ctx.Resp.Header().Set("Content-Type", "application/octet-stream")

	if downloadFilename != "" {
		ctx.Resp.Header().Set("Content-Disposition", httplib.EncodeContentDispositionAttachment(downloadFilename))
		ctx.AppendAccessControlExposeHeaders("Content-Disposition")
	}

	ctx.Resp.WriteHeader(statusCode)
	if ctx.Req.Method == http.MethodHead {
		return
	}
	if written, err := io.CopyN(ctx.Resp, content, contentLength); err != nil {
		log.Error("Error whilst copying LFS OID[%s] to the response after %d bytes. Error: %v", meta.Oid, written, err)
	}
}

// BatchHandler provides the batch api
func BatchHandler(ctx *context.Context) {
	var br lfs_module.BatchRequest
	if err := decodeJSON(ctx.Req, &br); err != nil {
		log.Trace("Unable to decode BATCH request vars: Error: %v", err)
		writeStatus(ctx, util.Iif(errors.Is(err, util.ErrInvalidArgument), http.StatusRequestEntityTooLarge, http.StatusBadRequest))
		return
	}

	var isUpload bool
	switch br.Operation {
	case "upload":
		isUpload = true
	case "download":
		isUpload = false
	default:
		log.Trace("Attempt to BATCH with invalid operation: %s", br.Operation)
		writeStatus(ctx, http.StatusBadRequest)
		return
	}

	rc := getRequestContext(ctx)

	accessMode := util.Iif(isUpload, perm_model.AccessModeWrite, perm_model.AccessModeRead)
	repository := getAuthenticatedRepository(ctx, rc, false, accessMode, auth_model.GetScopeLevelFromAccessMode(accessMode))
	if repository == nil {
		return
	}

	if setting.LFS.MaxBatchSize != 0 && len(br.Objects) > setting.LFS.MaxBatchSize {
		writeStatus(ctx, http.StatusRequestEntityTooLarge)
		return
	}

	contentStore := lfs_module.NewContentStore()

	oids := make([]string, 0, len(br.Objects))
	for _, p := range br.Objects {
		if p.IsValid() {
			oids = append(oids, p.Oid)
		}
	}
	metasByOid, err := git_model.GetLFSMetaObjectsByOids(ctx, repository.ID, oids)
	if err != nil {
		log.Error("Unable to get LFS MetaObjects for %s/%s. Error: %v", rc.User, rc.Repo, err)
		writeStatus(ctx, http.StatusInternalServerError)
		return
	}

	var responseObjects []*lfs_module.ObjectResponse

	for _, p := range br.Objects {
		if !p.IsValid() {
			responseObjects = append(responseObjects, buildObjectResponse(rc, p, false, false, &lfs_module.ObjectError{
				Code:    http.StatusUnprocessableEntity,
				Message: "Oid or size are invalid",
			}))
			continue
		}

		meta := metasByOid[p.Oid]

		if meta != nil && p.Size != meta.Size {
			responseObjects = append(responseObjects, buildObjectResponse(rc, p, false, false, &lfs_module.ObjectError{
				Code:    http.StatusUnprocessableEntity,
				Message: fmt.Sprintf("Object %s is not %d bytes", p.Oid, p.Size),
			}))
			continue
		}

		var exists bool // objects not linked to this repo need a hash-verified upload as proof of possession, cross-repo access is not trusted
		if meta != nil {
			if exists, err = contentStore.Exists(p); err != nil {
				log.Error("Unable to check if LFS object with ID '%s' exists for %s/%s. Error: %v", p.Oid, rc.User, rc.Repo, err)
				writeStatus(ctx, http.StatusInternalServerError)
				return
			}
		}

		var responseObject *lfs_module.ObjectResponse
		if isUpload {
			var err *lfs_module.ObjectError
			if !exists && setting.LFS.MaxFileSize > 0 && p.Size > setting.LFS.MaxFileSize {
				err = &lfs_module.ObjectError{
					Code:    http.StatusUnprocessableEntity,
					Message: fmt.Sprintf("Size must be less than or equal to %d", setting.LFS.MaxFileSize),
				}
			}

			responseObject = buildObjectResponse(rc, p, false, !exists, err)
		} else {
			var err *lfs_module.ObjectError
			if !exists {
				err = &lfs_module.ObjectError{
					Code:    http.StatusNotFound,
					Message: http.StatusText(http.StatusNotFound),
				}
			}

			responseObject = buildObjectResponse(rc, p, true, false, err)
		}
		responseObjects = append(responseObjects, responseObject)
	}

	respobj := &lfs_module.BatchResponse{Objects: responseObjects}

	ctx.Resp.Header().Set("Content-Type", lfs_module.MediaType)

	enc := json.NewEncoder(ctx.Resp)
	if err := enc.Encode(respobj); err != nil {
		log.Error("Failed to encode representation as json. Error: %v", err)
	}
}

// UploadHandler receives data from the client and puts it into the content store
func UploadHandler(ctx *context.Context) {
	rc := getRequestContext(ctx)

	p := lfs_module.Pointer{Oid: ctx.PathParam("oid")}
	var err error
	if p.Size, err = strconv.ParseInt(ctx.PathParam("size"), 10, 64); err != nil {
		writeStatusMessage(ctx, http.StatusUnprocessableEntity, err.Error())
		return
	}

	if !p.IsValid() {
		log.Trace("Attempt to access invalid LFS OID[%s] in %s/%s", p.Oid, rc.User, rc.Repo)
		writeStatus(ctx, http.StatusUnprocessableEntity)
		return
	}

	repository := getAuthenticatedRepository(ctx, rc, false, perm_model.AccessModeWrite, auth_model.Write)
	if repository == nil {
		return
	}

	if setting.LFS.MaxFileSize > 0 && p.Size > setting.LFS.MaxFileSize { // Clients can upload without calling the batch API.
		writeStatusMessage(ctx, http.StatusUnprocessableEntity, fmt.Sprintf("Size must be less than or equal to %d", setting.LFS.MaxFileSize))
		return
	}

	uploadOrVerify := func() error {
		contentStore := lfs_module.NewContentStore()
		stat, err := contentStore.Stat(p)
		if stat != nil {
			// The bytes already exist in the content store. Only skip proof of
			// possession when the object is already linked to *this* repo; never
			// trust cross-repo access (ctx.Doer is the repo owner for deploy keys),
			// which would let a caller link an object it cannot produce.
			meta, err := git_model.GetLFSMetaObjectByOid(ctx, repository.ID, p.Oid)
			if err != nil && !errors.Is(err, util.ErrNotExist) {
				log.Error("Unable to get LFS MetaObject [%s]. Error: %v", p.Oid, err)
				return err
			}
			if meta == nil {
				// The file exists but is not linked to this repo, or the file is being uploaded.
				// The upload gets verified by hashing and size comparison to prove access to it.
				// Keep in mind: here the file might be incomplete due to concurrent uploading, so the verification might fail.
				// ATTENTION: it's impossible to handle corrupted file on server-side at the moment,
				// we don't know whether a file is really corrupted, or it is being uploaded.
				if err := lfs_module.VerifyContent(p, ctx.Req.Body); err != nil {
					return err
				}
			}
		} else if errors.Is(err, fs.ErrNotExist) {
			// not exist, store it into the store
			if err := contentStore.Put(p, ctx.Req.Body); err != nil {
				log.Error("Error putting LFS MetaObject [%s] into content store. Error: %v", p.Oid, err)
				return err
			}
		} else {
			log.Error("Unable to check LFS OID[%s] stat. Error: %v", p.Oid, err)
			return err
		}
		_, err = git_model.NewLFSMetaObject(ctx, repository.ID, p)
		return err
	}

	defer ctx.Req.Body.Close()
	if err := uploadOrVerify(); err != nil {
		if errors.Is(err, lfs_module.ErrSizeMismatch) || errors.Is(err, lfs_module.ErrHashMismatch) {
			log.Error("Upload does not match LFS MetaObject [%s]. Error: %v", p.Oid, err)
			writeStatusMessage(ctx, http.StatusUnprocessableEntity, err.Error())
		} else {
			log.Error("Error whilst uploadOrVerify LFS OID[%s]: %v", p.Oid, err)
			writeStatus(ctx, http.StatusInternalServerError)
		}
		// Do not remove the LFS MetaObject here: this request only creates it after the content is verified and stored,
		// an invalid request should not remove the existing correct record.
		// If two requests are uploading (the file is incomplete):
		// * one will keep writing the file content
		// * one will fail the verification because it reads an incomplete file, the failure should be just be ignored
		// In the end, the first one will complete the upload and insert a new LFS MetaObject record.
		return
	}

	writeStatus(ctx, http.StatusOK)
}

// VerifyHandler verify oid and its size from the content store
func VerifyHandler(ctx *context.Context) {
	var p lfs_module.Pointer
	if err := decodeJSON(ctx.Req, &p); err != nil {
		writeStatus(ctx, http.StatusUnprocessableEntity)
		return
	}

	rc := getRequestContext(ctx)

	meta := getAuthenticatedMeta(ctx, rc, p, perm_model.AccessModeWrite)
	if meta == nil {
		return
	}

	contentStore := lfs_module.NewContentStore()
	ok, err := contentStore.Verify(meta.Pointer)

	status := http.StatusOK
	if err != nil {
		log.Error("Error whilst verifying LFS OID[%s]: %v", p.Oid, err)
		status = http.StatusInternalServerError
	} else if !ok {
		status = http.StatusNotFound
	}
	writeStatus(ctx, status)
}

const maxJSONBodySize = 1024 * 1024 // a default git-lfs batch of 100 pointers takes about 9 KiB

func decodeJSON(req *http.Request, v any) error {
	return jsonlimit.DecodeWithLimit(req.Body, maxJSONBodySize, v)
}

func getRequestContext(ctx *context.Context) *requestContext {
	ownerName := ctx.PathParam("username")
	repoName := strings.TrimSuffix(ctx.PathParam("reponame"), ".git")
	return &requestContext{
		User:          ownerName,
		Repo:          repoName,
		Authorization: ctx.Req.Header.Get("Authorization"),
		RepoGitURL:    httplib.GuessCurrentAppURL(ctx) + url.PathEscape(ownerName) + "/" + url.PathEscape(repoName+".git"),
	}
}

func getAuthenticatedMeta(ctx *context.Context, rc *requestContext, p lfs_module.Pointer, accessMode perm_model.AccessMode) *git_model.LFSMetaObject {
	if !p.IsValid() {
		log.Info("Attempt to access invalid LFS OID[%s] in %s/%s", p.Oid, rc.User, rc.Repo)
		writeStatusMessage(ctx, http.StatusUnprocessableEntity, "Oid or size are invalid")
		return nil
	}

	repository := getAuthenticatedRepository(ctx, rc, false, accessMode, auth_model.GetScopeLevelFromAccessMode(accessMode))
	if repository == nil {
		return nil
	}

	meta, err := git_model.GetLFSMetaObjectByOid(ctx, repository.ID, p.Oid)
	if err != nil {
		log.Error("Unable to get LFS OID[%s] Error: %v", p.Oid, err)
		writeStatus(ctx, http.StatusNotFound)
		return nil
	}

	return meta
}

func getAuthenticatedRepository(ctx *context.Context, rc *requestContext, requireSigned bool, accessMode perm_model.AccessMode, scope auth_model.AccessTokenScopeLevel) *repo_model.Repository {
	context.CheckRepoScopedToken(ctx, scope) // before the lookup: a token without the scope must not learn which repositories exist
	if ctx.Written() {
		return nil
	}

	repository, err := repo_model.GetRepositoryByOwnerAndName(ctx, rc.User, rc.Repo)
	if repo_model.IsErrRepoNotExist(err) {
		repository, err = getRenamedRepository(ctx, rc.User, rc.Repo)
	}
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		log.Error("Unable to get repository: %s/%s Error: %v", rc.User, rc.Repo, err)
		writeStatus(ctx, http.StatusInternalServerError)
		return nil
	}

	// a missing repository gets the same answer as one the doer cannot access
	if repository == nil || !authenticate(ctx, repository, rc.Authorization, requireSigned, accessMode) {
		switch {
		case !ctx.IsSigned:
			requireAuth(ctx)
		case repository != nil && accessMode == perm_model.AccessModeWrite && authenticate(ctx, repository, rc.Authorization, requireSigned, perm_model.AccessModeRead):
			writeStatus(ctx, http.StatusForbidden)
		default:
			writeStatus(ctx, http.StatusNotFound) // not 401: git-lfs would discard the credentials it sent and ask again
		}
		return nil
	}

	return repository
}

func getRenamedRepository(ctx stdCtx.Context, ownerName, repoName string) (*repo_model.Repository, error) {
	var ownerID int64
	owner, err := user_model.GetUserByName(ctx, ownerName)
	if err == nil {
		ownerID = owner.ID
	} else if user_model.IsErrUserNotExist(err) {
		ownerID, err = user_model.LookupUserRedirect(ctx, ownerName)
	}
	if err != nil {
		return nil, err
	}

	repo, err := repo_model.GetRepositoryByName(ctx, ownerID, repoName)
	if !repo_model.IsErrRepoNotExist(err) {
		return repo, err
	}
	repoID, err := repo_model.LookupRedirect(ctx, ownerID, repoName)
	if err != nil {
		return nil, err
	}
	return repo_model.GetRepositoryByID(ctx, repoID)
}

func buildObjectResponse(rc *requestContext, pointer lfs_module.Pointer, download, upload bool, err *lfs_module.ObjectError) *lfs_module.ObjectResponse {
	rep := &lfs_module.ObjectResponse{Pointer: pointer}
	if err != nil {
		rep.Error = err
	} else {
		rep.Actions = make(map[string]*lfs_module.Link)
		if download {
			var link *lfs_module.Link
			if setting.LFS.Storage.ServeDirect() {
				// If we have a signed url (S3, object storage), redirect to this directly.
				// DO NOT USE the http POST method coming from the lfs batch endpoint
				u, err := storage.LFS.ServeDirectURL(pointer.RelativePath(), pointer.Oid, http.MethodGet, nil)
				if u != nil && err == nil {
					link = lfs_module.NewLink(u.String()) // Presigned url does not need the Authorization header
				}
			}
			if link == nil {
				link = lfs_module.NewLink(rc.DownloadLink(pointer)).WithHeader("Authorization", rc.Authorization)
			}
			rep.Actions["download"] = link
		}
		if upload {
			// Set Transfer-Encoding header to enable chunked uploads. Required by git-lfs client to do chunked transfer.
			// See: https://github.com/git-lfs/git-lfs/blob/main/tq/basic_upload.go#L58-59
			rep.Actions["upload"] = lfs_module.NewLink(rc.UploadLink(pointer)).
				WithHeader("Authorization", rc.Authorization).
				WithHeader("Transfer-Encoding", "chunked")

			// "Accept" header is the workaround for git-lfs < 2.8.0 (before 2019).
			// This workaround could be removed in the future: https://github.com/git-lfs/git-lfs/issues/3662
			rep.Actions["verify"] = lfs_module.NewLink(rc.VerifyLink(pointer)).
				WithHeader("Authorization", rc.Authorization).
				WithHeader("Accept", lfs_module.AcceptHeader)
		}
	}
	return rep
}

func writeStatus(ctx *context.Context, status int) {
	writeStatusMessage(ctx, status, http.StatusText(status))
}

func writeStatusMessage(ctx *context.Context, status int, message string) {
	ctx.Resp.Header().Set("Content-Type", lfs_module.MediaType)
	ctx.Resp.WriteHeader(status)

	er := lfs_module.ErrorResponse{Message: message}

	enc := json.NewEncoder(ctx.Resp)
	if err := enc.Encode(er); err != nil {
		log.Error("Failed to encode error response as json. Error: %v", err)
	}
}

// authenticate uses the authorization string to determine whether
// to proceed. This server assumes an HTTP Basic auth format.
func authenticate(ctx *context.Context, repository *repo_model.Repository, authorization string, requireSigned bool, accessMode perm_model.AccessMode) bool {
	// it works for both anonymous request and signed-in user, then perm.CanAccess will do the permission check
	perm, err := access_model.GetDoerRepoPermission(ctx, repository, ctx.Doer)
	if err != nil {
		log.Error("Unable to GetDoerRepoPermission for user %-v in repo %-v Error: %v", ctx.Doer, repository, err)
		return false
	}

	// if it doesn't require sign-in and anonymous user has access, return true
	// if the user is already signed in (for example: by session auth method), and the doer can access, return true
	if perm.CanAccess(accessMode, unit.TypeCode) && ((!requireSigned && !setting.Service.RequireSignInViewStrict) || ctx.IsSigned) {
		return true
	}

	// now, either sign-in is required or the ctx.Doer cannot access, check the LFS token
	// however, "ctx.Doer exists but cannot access then check LFS token" should not really happen:
	// * why a request can be sent with both valid user session and valid LFS token then use LFS token to access?
	user, err := parseToken(ctx, authorization, repository, accessMode)
	if err != nil {
		// Most of these are Warn level - the true internal server errors are logged in parseToken already
		log.Warn("Authentication failure for provided token with Error: %v", err)
		return false
	}
	ctx.Doer = user
	return true
}

func handleLFSToken(ctx stdCtx.Context, tokenSHA string, target *repo_model.Repository, mode perm_model.AccessMode) (*user_model.User, error) {
	token, err := jwt.ParseWithClaims(tokenSHA, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return setting.LFS.JWTSecretBytes, nil
	})
	if err != nil {
		return nil, errors.New("invalid token")
	}

	claims, claimsOk := token.Claims.(*Claims)
	if !token.Valid || !claimsOk {
		return nil, errors.New("invalid token claim")
	}

	if claims.RepoID != target.ID {
		return nil, errors.New("invalid token claim")
	}

	if mode == perm_model.AccessModeWrite && claims.Op != "upload" {
		return nil, errors.New("invalid token claim")
	}

	u, err := user_model.GetDoerPermissionUser(ctx, claims.UserID, claims.UserExtDoerData)
	if err != nil {
		log.Error("Unable to GetDoerUser[%d]: Error: %v", claims.UserID, err)
		return nil, err
	}
	if !u.IsActive || u.ProhibitLogin {
		return nil, util.NewPermissionDeniedErrorf("not allowed to access any repository")
	}

	perm, err := access_model.GetDoerRepoPermission(ctx, target, u)
	if err != nil {
		log.Error("Unable to GetDoerRepoPermission for user[%d] repo[%d]: %v", claims.UserID, target.ID, err)
		return nil, err
	}
	if !perm.CanAccess(mode, unit.TypeCode) {
		return nil, util.NewPermissionDeniedErrorf("no permission to access the repository")
	}
	return u, nil
}

func parseToken(ctx stdCtx.Context, authorization string, target *repo_model.Repository, mode perm_model.AccessMode) (*user_model.User, error) {
	if authorization == "" {
		return nil, errors.New("no token")
	}
	parsed, ok := httpauth.ParseAuthorizationHeader(authorization)
	if !ok || parsed.BearerToken == nil {
		return nil, errors.New("token not found")
	}
	return handleLFSToken(ctx, parsed.BearerToken.Token, target, mode)
}

func requireAuth(ctx *context.Context) {
	ctx.Resp.Header().Set("WWW-Authenticate", `Basic realm="gitea-lfs"`)
	writeStatus(ctx, http.StatusUnauthorized)
}
