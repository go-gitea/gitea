// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"path"
	"sort"
	"strings"
	"uuid"

	"gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	actions_service "gitea.dev/services/actions"
)

type saveUploadChunkOptions struct {
	start          int64
	end            *int64
	checkMd5       bool
	storageDir     string
	filenamePrefix string
}

func makeTmpPathNameV3(runID int64) string {
	return fmt.Sprintf("tmp-upload/run-%d", runID)
}

func makeTmpPathNameV4(runID int64) string {
	return fmt.Sprintf("tmp-upload/run-%d-v4", runID)
}

// Pending server-mediated V4 uploads use a unique storage prefix. Older pending
// uploads without this prefix retain their original layout during upgrades.
const v4GenerationPrefix = actions.ArtifactUploadGenerationPrefix

func newV4UploadGeneration(artifact *actions.ActionArtifact) string {
	return fmt.Sprintf("%s%d/%d/%s", v4GenerationPrefix, artifact.RunID, artifact.ID, uuid.New().String())
}

func v4UploadGeneration(artifact *actions.ActionArtifact) string {
	if strings.HasPrefix(artifact.StoragePath, v4GenerationPrefix) {
		return artifact.StoragePath
	}
	return ""
}

func v4ChunkDir(artifact *actions.ActionArtifact) string {
	if generation := v4UploadGeneration(artifact); generation != "" {
		return generation
	}
	return makeTmpPathNameV4(artifact.RunID)
}

func makeChunkFilenameV3(runID, artifactID, start int64, endPtr *int64) string {
	var end int64
	if endPtr != nil {
		end = *endPtr
	}
	return fmt.Sprintf("%d-%d-%d-%d.chunk", runID, artifactID, start, end)
}

func parseChunkFileItemV3(st storage.ObjectStorage, fpath string) (*chunkFileItem, error) {
	baseName := path.Base(fpath)
	if strings.HasPrefix(fpath, v4GenerationPrefix) && strings.HasPrefix(baseName, "append-") {
		id, rest, ok := strings.Cut(strings.TrimPrefix(baseName, "append-"), "--")
		parsed, err := uuid.Parse(id)
		if !ok || err != nil || parsed.String() != id {
			return nil, errors.New("invalid append candidate name")
		}
		baseName = rest
	}
	if !strings.HasSuffix(baseName, ".chunk") {
		return nil, errSkipChunkFile
	}

	var item chunkFileItem
	var unusedRunID int64
	if _, err := fmt.Sscanf(baseName, "%d-%d-%d-%d.chunk", &unusedRunID, &item.ArtifactID, &item.Start, &item.End); err != nil {
		return nil, err
	}

	item.Path = fpath
	if item.End == 0 {
		fi, err := st.Stat(item.Path)
		if err != nil {
			return nil, err
		}
		item.Size = fi.Size()
		item.End = item.Start + item.Size - 1
	} else {
		item.Size = item.End - item.Start + 1
	}
	return &item, nil
}

func uploadChunkPath(runID, artifactID int64, opts saveUploadChunkOptions) string {
	storageDir := opts.storageDir
	if storageDir == "" {
		storageDir = makeTmpPathNameV3(runID)
	}
	return fmt.Sprintf("%s/%s%s", storageDir, opts.filenamePrefix, makeChunkFilenameV3(runID, artifactID, opts.start, opts.end))
}

func saveUploadChunkV3(st storage.ObjectStorage, ctx *ArtifactContext, artifact *actions.ActionArtifact,
	runID int64, opts saveUploadChunkOptions,
) (writtenSize int64, retErr error) {
	storagePath := uploadChunkPath(runID, artifact.ID, opts)

	// "end" is optional, so "contentSize=-1" means read until EOF
	contentSize := int64(-1)
	if opts.end != nil {
		contentSize = *opts.end - opts.start + 1
	}

	var r io.Reader = ctx.Req.Body
	var hasher hash.Hash
	if opts.checkMd5 {
		// use io.TeeReader to avoid reading all body to md5 sum.
		// it writes data to hasher after reading end
		// if hash is not matched, delete the read-end result
		hasher = md5.New()
		r = io.TeeReader(r, hasher)
	}
	// save chunk to storage
	writtenSize, err := st.Save(storagePath, r, contentSize)
	if err != nil {
		return 0, fmt.Errorf("save chunk to storage error: %w", err)
	}

	defer func() {
		if retErr != nil {
			if err := st.Delete(storagePath); err != nil {
				log.Error("Error deleting chunk: %s, %v", storagePath, err)
			}
		}
	}()

	if contentSize != -1 && writtenSize != contentSize {
		return writtenSize, fmt.Errorf("writtenSize %d does not match contentSize %d", writtenSize, contentSize)
	}
	if opts.checkMd5 {
		// check md5
		reqMd5String := ctx.Req.Header.Get(artifactXActionsResultsMD5Header)
		chunkMd5String := base64.StdEncoding.EncodeToString(hasher.Sum(nil))
		log.Debug("[artifact] check chunk md5, sum: %s, header: %s", chunkMd5String, reqMd5String)
		// if md5 not match, delete the chunk
		if reqMd5String != chunkMd5String {
			return writtenSize, errors.New("md5 not match")
		}
	}
	log.Debug("[artifact] save chunk %s, size: %d, artifact id: %d, start: %d, size: %d", storagePath, writtenSize, artifact.ID, opts.start, contentSize)
	return writtenSize, nil
}

func saveUploadChunkV3GetTotalSize(st storage.ObjectStorage, ctx *ArtifactContext, artifact *actions.ActionArtifact, runID int64) (totalSize int64, _ error) {
	// parse content-range header, format: bytes 0-1023/146515
	contentRange := ctx.Req.Header.Get("Content-Range")
	var start, end int64
	if _, err := fmt.Sscanf(contentRange, "bytes %d-%d/%d", &start, &end, &totalSize); err != nil {
		return 0, fmt.Errorf("parse content range error: %w", err)
	}
	_, err := saveUploadChunkV3(st, ctx, artifact, runID, saveUploadChunkOptions{start: start, end: &end, checkMd5: true})
	if err != nil {
		return 0, err
	}
	return totalSize, nil
}

// Returns uploaded length and the exact candidate path.
func appendUploadChunkV3(st storage.ObjectStorage, ctx *ArtifactContext, artifact *actions.ActionArtifact, runID, start int64) (int64, string, error) {
	opts := saveUploadChunkOptions{start: start, storageDir: v4UploadGeneration(artifact)}
	if opts.storageDir != "" {
		opts.filenamePrefix = "append-" + uuid.New().String() + "--"
	}
	if ctx.Req.ContentLength > 0 {
		end := start + ctx.Req.ContentLength - 1
		opts.end = &end
	}
	n, err := saveUploadChunkV3(st, ctx, artifact, runID, opts)
	return n, uploadChunkPath(runID, artifact.ID, opts), err
}

type chunkFileItem struct {
	ArtifactID int64
	Path       string

	// these offset/size related fields might be missing when parsing, they will be filled in the listing functions
	Size  int64
	Start int64
	End   int64 // inclusive: Size=10, Start=0, End=9

	ChunkName string // v4 only
}

func listV3UnorderedChunksMapByRunID(st storage.ObjectStorage, runID int64) (map[int64][]*chunkFileItem, error) {
	storageDir := makeTmpPathNameV3(runID)
	var chunks []*chunkFileItem
	if err := st.IterateObjects(storageDir, func(fpath string, obj storage.Object) error {
		item, err := parseChunkFileItemV3(st, fpath)
		if errors.Is(err, errSkipChunkFile) {
			return nil
		} else if err != nil {
			return fmt.Errorf("unable to parse chunk name: %v", fpath)
		}
		chunks = append(chunks, item)
		return nil
	}); err != nil {
		return nil, err
	}
	// chunks group by artifact id
	chunksMap := make(map[int64][]*chunkFileItem)
	for _, c := range chunks {
		chunksMap[c.ArtifactID] = append(chunksMap[c.ArtifactID], c)
	}
	return chunksMap, nil
}

// Fail closed on ambiguous or uncommitted offset candidates. Never choose an
// arbitrary overlapping chunk, even when the client omits a checksum.
func validateAppendChunks(chunks []*chunkFileItem, logicalSize, storedSize int64) error {
	var next int64
	for _, chunk := range chunks {
		if chunk.Start != next || chunk.Size < 0 || chunk.End < chunk.Start-1 || chunk.End-chunk.Start+1 != chunk.Size || chunk.End == math.MaxInt64 {
			return errors.New("ambiguous append chunk ranges")
		}
		if chunk.Size == 0 && len(chunks) != 1 {
			return errors.New("ambiguous empty append chunk")
		}
		next = chunk.End + 1
	}
	if next != logicalSize || next != storedSize {
		return errors.New("append chunks do not match committed size")
	}
	return nil
}

func listOrderedChunksForArtifact(st storage.ObjectStorage, artifact *actions.ActionArtifact, blist *BlockList) ([]*chunkFileItem, error) {
	runID, artifactID := artifact.RunID, artifact.ID
	emptyListAsError := func(chunks []*chunkFileItem) ([]*chunkFileItem, error) {
		if len(chunks) == 0 {
			return nil, fmt.Errorf("no chunk found for artifact id: %d", artifactID)
		}
		return chunks, nil
	}

	storageDir := v4ChunkDir(artifact)
	var chunks []*chunkFileItem
	var chunkMapV4 map[string]*chunkFileItem

	if blist != nil {
		// make a dummy map for quick lookup of chunk names, the values are nil now and will be filled after iterating storage objects
		chunkMapV4 = map[string]*chunkFileItem{}
		for _, name := range blist.Latest {
			chunkMapV4[name] = nil
		}
	}

	if err := st.IterateObjects(storageDir, func(fpath string, obj storage.Object) error {
		item, err := parseChunkFileItemV4(st, artifactID, fpath)
		if errors.Is(err, errSkipChunkFile) {
			return nil
		} else if err != nil {
			return fmt.Errorf("unable to parse chunk name: %v", fpath)
		}

		// Single chunk upload with block id
		if _, ok := chunkMapV4[item.ChunkName]; ok {
			chunkMapV4[item.ChunkName] = item
		} else if chunkMapV4 == nil {
			if chunks != nil {
				return errors.New("blockmap is required for chunks > 1")
			}
			chunks = []*chunkFileItem{item}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	if blist == nil && chunks == nil {
		if generation := v4UploadGeneration(artifact); generation != "" {
			if err := st.IterateObjects(generation, func(fpath string, _ storage.Object) error {
				item, err := parseChunkFileItemV3(st, fpath)
				if errors.Is(err, errSkipChunkFile) {
					return nil
				}
				if err != nil {
					return err
				}
				if item.ArtifactID == artifactID {
					chunks = append(chunks, item)
				}
				return nil
			}); err != nil {
				return nil, err
			}
		} else {
			chunkUnorderedItemsMapV3, err := listV3UnorderedChunksMapByRunID(st, runID)
			if err != nil {
				return nil, err
			}
			chunks = chunkUnorderedItemsMapV3[artifactID]
		}
		sort.Slice(chunks, func(i, j int) bool { return chunks[i].Start < chunks[j].Start })
		if v4UploadGeneration(artifact) != "" {
			if err := validateAppendChunks(chunks, artifact.FileSize, artifact.FileCompressedSize); err != nil {
				return nil, err
			}
		}
		return emptyListAsError(chunks)
	}

	if len(chunks) == 0 && blist != nil {
		for i, name := range blist.Latest {
			chunk := chunkMapV4[name]
			if chunk == nil {
				return nil, fmt.Errorf("missing chunk (%d/%d): %s", i, len(blist.Latest), name)
			}
			chunks = append(chunks, chunk)
		}
	}
	for i, chunk := range chunks {
		if i == 0 {
			chunk.End += chunk.Size - 1
		} else {
			chunk.Start = chunkMapV4[blist.Latest[i-1]].End + 1
			chunk.End = chunk.Start + chunk.Size - 1
		}
	}
	return emptyListAsError(chunks)
}

func mergeChunksForRun(ctx *ArtifactContext, st storage.ObjectStorage, runID, runAttemptID int64, artifactName string) error {
	// read all db artifacts by name
	artifacts, err := db.Find[actions.ActionArtifact](ctx, actions.FindArtifactsOptions{
		RunID:         runID,
		RunAttemptIDs: []int64{runAttemptID},
		ArtifactName:  artifactName,
	})
	if err != nil {
		return err
	}
	// read all uploading chunks from storage
	unorderedChunksMap, err := listV3UnorderedChunksMapByRunID(st, runID)
	if err != nil {
		return err
	}
	// range db artifacts to merge chunks
	for _, art := range artifacts {
		chunks, ok := unorderedChunksMap[art.ID]
		if !ok {
			log.Debug("artifact %d chunks not found", art.ID)
			continue
		}
		if err := mergeAndPublishArtifact(ctx, chunks, st, art, "", "storage_path", "status", "file_compressed_size", "storage_encoding"); err != nil {
			// Legacy clients may confirm before all files have finished uploading.
			// Leave incomplete files pending; V4 finalization still rejects them.
			if errors.Is(err, errIncompleteArtifactChunks) {
				continue
			}
			return err
		}
	}
	return nil
}

func generateArtifactStoragePath(artifact *actions.ActionArtifact) string {
	// if chunk is gzip, use gz as extension
	// download-artifact action will use content-encoding header to decide if it should decompress the file
	extension := "chunk"
	if artifact.ContentEncodingOrType == actions.ContentEncodingV3Gzip {
		extension = "chunk.gz"
	}

	return fmt.Sprintf("%d/%d/%s.%s", artifact.RunID%255, artifact.ID%255, uuid.New().String(), extension)
}

// mergeAndPublishArtifact retains upload chunks and the previous object until the new database pointer is published.
func mergeAndPublishArtifact(ctx context.Context, chunks []*chunkFileItem, st storage.ObjectStorage, artifact *actions.ActionArtifact, checksum string, cols ...string) error {
	oldStatus, oldPath := artifact.Status, artifact.StoragePath
	return mergeAndPublishArtifactWithUpdate(ctx, chunks, st, artifact, checksum, func() error {
		return actions.PublishFinalizedArtifact(ctx, artifact, oldStatus, oldPath, cols...)
	})
}

var errIncompleteArtifactChunks = errors.New("artifact chunks are incomplete")

func mergeAndPublishArtifactWithUpdate(ctx context.Context, chunks []*chunkFileItem, st storage.ObjectStorage, artifact *actions.ActionArtifact, checksum string, update func() error) error {
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].Start < chunks[j].Start })
	allChunks := make([]*chunkFileItem, 0, len(chunks))
	startAt := int64(-1)
	for _, c := range chunks {
		if c.Start == startAt+1 {
			allChunks = append(allChunks, c)
			startAt = c.End
		}
	}
	if startAt+1 != artifact.FileCompressedSize {
		return errIncompleteArtifactChunks
	}
	if checksum != "" && !strings.HasPrefix(checksum, "sha256:") {
		setting.PanicInDevOrTesting("unsupported checksum format: %s, will skip the checksum verification", checksum)
		checksum = ""
	}
	open := func() (io.ReadCloser, error) { return &artifactChunkReader{st: st, chunks: allChunks}, nil }
	old := *artifact
	candidate := old
	candidate.StoragePath = generateArtifactStoragePath(artifact)
	if generation := v4UploadGeneration(&old); generation != "" {
		// Record ownership before any candidate write. A process death leaves a
		// marker that can be recovered without scanning the artifact store.
		attempt := strings.TrimPrefix(generation, v4GenerationPrefix) + "/" + uuid.New().String()
		marker := actions.ArtifactPublicationMarkerPrefix + attempt
		if _, err := st.Save(marker, strings.NewReader("1"), 1); err != nil {
			return fmt.Errorf("record artifact publication: %w", err)
		}
		candidate.StoragePath = actions.ArtifactPublicationObjectPrefix + attempt + "/artifact.chunk"
	}

	candidate.StorageEncoding = actions.StorageEncodingNone
	comp, err := actions_service.CompressArtifactFromReader(ctx, st, &candidate, setting.Actions.ArtifactStorageCompression, open, checksum)
	if err != nil {
		log.Warn("Artifact compression failed, keeping original representation: %v", err)
	}
	if comp != nil && comp.Compressed {
		candidate.StoragePath = comp.NewPath
		candidate.FileCompressedSize = comp.StoredSize
		candidate.StorageEncoding = comp.Encoding
	} else {
		if err := ctx.Err(); err != nil {
			return err
		}
		reader, err := open()
		if err != nil {
			return err
		}
		var src io.Reader = reader
		h := sha256.New()
		if checksum != "" {
			src = io.TeeReader(src, h)
		}
		written, err := st.Save(candidate.StoragePath, src, candidate.FileCompressedSize)
		err = errors.Join(err, reader.Close())
		if err == nil && written != candidate.FileCompressedSize {
			err = errors.New("merged file size is not equal to chunk length")
		}
		if err == nil && checksum != "" && checksum != "sha256:"+hex.EncodeToString(h.Sum(nil)) {
			err = errors.New("artifact upload checksum mismatch")
		}
		if err != nil {
			_ = st.Delete(candidate.StoragePath)
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		_ = st.Delete(candidate.StoragePath)
		return err
	}
	candidate.Status = actions.ArtifactStatusUploadConfirmed
	*artifact = candidate
	if err := update(); err != nil {
		*artifact = old
		// A database transport failure may have occurred after commit. Retain the candidate
		// unless the database explicitly rejected the conditional update.
		if errors.Is(err, actions.ErrArtifactPublicationConflict) {
			_ = st.Delete(candidate.StoragePath)
		}
		return fmt.Errorf("update artifact: %w", err)
	}
	for _, c := range chunks {
		if err := st.Delete(c.Path); err != nil {
			log.Warn("Error deleting chunk: %s, %v", c.Path, err)
		}
	}
	if old.StoragePath != "" && old.StoragePath != candidate.StoragePath && v4UploadGeneration(&old) == "" {
		if err := st.Delete(old.StoragePath); err != nil {
			log.Warn("Error deleting old artifact: %s, %v", old.StoragePath, err)
		}
	}
	return nil
}

// Only one upload chunk is open at a time, including for remote storage.
type artifactChunkReader struct {
	st      storage.ObjectStorage
	chunks  []*chunkFileItem
	current io.ReadCloser
}

func (r *artifactChunkReader) Read(p []byte) (int, error) {
	for {
		if r.current == nil {
			if len(r.chunks) == 0 {
				return 0, io.EOF
			}
			obj, err := r.st.Open(r.chunks[0].Path)
			if err != nil {
				return 0, err
			}
			r.current = obj
			r.chunks = r.chunks[1:]
		}
		n, err := r.current.Read(p)
		if err != io.EOF {
			return n, err
		}
		closeErr := r.current.Close()
		r.current = nil
		if closeErr != nil {
			return n, closeErr
		}
		if n > 0 {
			return n, nil
		}
	}
}

func (r *artifactChunkReader) Close() error {
	if r.current == nil {
		return nil
	}
	err := r.current.Close()
	r.current = nil
	return err
}
