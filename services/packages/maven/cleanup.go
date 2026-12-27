// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package maven

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"gitea.dev/models/db"
	packages_model "gitea.dev/models/packages"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	maven_module "gitea.dev/modules/packages/maven"
	"gitea.dev/modules/setting"
	packages_service "gitea.dev/services/packages"
)

func CleanupSnapshotVersions(ctx context.Context) error {
	retainBuilds := setting.Packages.RetainMavenSnapshotBuilds
	if retainBuilds < 1 {
		return nil
	}

	pvs, _, err := packages_model.SearchVersions(ctx, &packages_model.PackageSearchOptions{
		Type:            packages_model.TypeMaven,
		Version:         packages_model.SearchValue{Value: "%-snapshot"},
		IsInternal:      optional.Some(false),
		HasFileWithName: maven_module.MetadataFileName,
	})
	if err != nil {
		return err
	}

	for _, pv := range pvs {
		if ctx.Err() != nil {
			return db.ErrCancelledf("While cleaning up Maven snapshot versions")
		}
		if err := cleanupSnapshotVersion(ctx, pv, retainBuilds); err != nil {
			log.Error("Maven snapshot cleanup of package version %d failed: %v", pv.ID, err)
		}
	}
	return nil
}

func cleanupSnapshotVersion(ctx context.Context, pv *packages_model.PackageVersion, retainBuilds int) error {
	var metadata maven_module.Metadata
	if err := json.Unmarshal([]byte(pv.MetadataJSON), &metadata); err != nil {
		return err
	}
	if metadata.ArtifactID == "" {
		return nil // no pom uploaded yet
	}

	pfs, err := packages_model.GetFilesByVersionID(ctx, pv.ID)
	if err != nil {
		return err
	}

	// the metadata is not validated on upload, so rank the stored builds
	var metadataFile *packages_model.PackageFile
	buildFiles := make(map[maven_module.SnapshotBuild][]*packages_model.PackageFile)
	for _, pf := range pfs {
		if pf.Name == maven_module.MetadataFileName {
			metadataFile = pf
		} else if build, ok := maven_module.ParseSnapshotBuild(metadata.ArtifactID, pv.Version, pf.Name); ok {
			buildFiles[build] = append(buildFiles[build], pf)
		}
	}
	if metadataFile == nil || len(buildFiles) <= retainBuilds {
		return nil
	}
	builds := slices.SortedFunc(maps.Keys(buildFiles), maven_module.SnapshotBuild.Compare)

	snapshot, err := readSnapshotMetadata(ctx, metadataFile)
	if err != nil {
		return err
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		for _, build := range builds[:len(builds)-retainBuilds] {
			for _, pf := range buildFiles[build] {
				if snapshot.IsReferenced(metadata.ArtifactID, build, pf.Name) {
					continue
				}
				if err := packages_service.DeletePackageFile(ctx, pf); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func readSnapshotMetadata(ctx context.Context, metadataFile *packages_model.PackageFile) (*maven_module.SnapshotMetadata, error) {
	pb, err := packages_model.GetBlobByID(ctx, metadataFile.BlobID)
	if err != nil {
		return nil, err
	}
	stream, err := packages_service.OpenBlobStream(pb)
	if err != nil {
		return nil, err
	}
	defer stream.Close()

	snapshot, err := maven_module.ParseSnapshotMetadata(stream)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", maven_module.MetadataFileName, err)
	}
	return snapshot, nil
}
