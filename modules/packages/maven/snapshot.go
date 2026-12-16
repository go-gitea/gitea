// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package maven

import (
	"encoding/xml"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
)

const MetadataFileName = "maven-metadata.xml"

// SnapshotVersion represents a file advertised by the snapshot metadata
type SnapshotVersion struct {
	Classifier string `xml:"classifier"`
	Extension  string `xml:"extension"`
	Value      string `xml:"value"`
}

// FileName returns the name of the file the snapshot version refers to
func (v SnapshotVersion) FileName(artifactID string) string {
	name := artifactID + "-" + v.Value
	if v.Classifier != "" {
		name += "-" + v.Classifier
	}
	return name + "." + v.Extension
}

// SnapshotMetadata represents the builds the maven-metadata.xml of a snapshot version refers to
type SnapshotMetadata struct {
	Timestamp   string            `xml:"versioning>snapshot>timestamp"`
	BuildNumber string            `xml:"versioning>snapshot>buildNumber"`
	Versions    []SnapshotVersion `xml:"versioning>snapshotVersions>snapshotVersion"`
}

// IsReferenced reports whether clients may resolve the file through the metadata
func (m *SnapshotMetadata) IsReferenced(artifactID, version, filename string) bool {
	if m.Timestamp != "" && m.BuildNumber != "" {
		// Maven resolves every file from this build when the metadata lists no snapshotVersions
		rest, ok := strings.CutPrefix(filename, snapshotFilePrefix(artifactID, version)+m.Timestamp+"-"+m.BuildNumber)
		if ok && (strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "-")) {
			return true
		}
	}
	return slices.ContainsFunc(m.Versions, func(v SnapshotVersion) bool {
		name := v.FileName(artifactID)
		return filename == name || strings.HasPrefix(filename, name+".") // signatures like .asc belong to the file
	})
}

// ParseSnapshotMetadata parses the maven-metadata.xml of a snapshot version
func ParseSnapshotMetadata(r io.Reader) (*SnapshotMetadata, error) {
	var m SnapshotMetadata
	dec := xml.NewDecoder(r)
	dec.CharsetReader = charset.NewReaderLabel
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

var snapshotBuildPattern = regexp.MustCompile(`^\d{8}\.\d{6}-(\d+)[-.]`)

func snapshotFilePrefix(artifactID, version string) string {
	return artifactID + "-" + strings.TrimSuffix(version, "-SNAPSHOT") + "-"
}

// ParseSnapshotBuildNumber extracts the build number from a timestamped snapshot file name
func ParseSnapshotBuildNumber(artifactID, version, filename string) (int, bool) {
	rest, ok := strings.CutPrefix(filename, snapshotFilePrefix(artifactID, version))
	if !ok {
		return 0, false
	}
	m := snapshotBuildPattern.FindStringSubmatch(rest)
	if m == nil {
		return 0, false
	}
	build, err := strconv.Atoi(m[1])
	return build, err == nil
}
