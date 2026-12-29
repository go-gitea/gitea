// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package maven

import (
	"cmp"
	"encoding/xml"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html/charset"
)

const MetadataFileName = "maven-metadata.xml"

type SnapshotBuild struct {
	Timestamp string `xml:"timestamp"`
	Number    int    `xml:"buildNumber"`
}

func (b SnapshotBuild) Compare(other SnapshotBuild) int {
	return cmp.Or(strings.Compare(b.Timestamp, other.Timestamp), cmp.Compare(b.Number, other.Number))
}

type snapshotFile struct {
	Classifier string `xml:"classifier"`
	Extension  string `xml:"extension"`
	Value      string `xml:"value"`
}

func (f snapshotFile) name(artifactID string) string {
	name := artifactID + "-" + f.Value
	if f.Classifier != "" {
		name += "-" + f.Classifier
	}
	return name + "." + f.Extension
}

type SnapshotMetadata struct {
	Snapshot SnapshotBuild  `xml:"versioning>snapshot"`
	Files    []snapshotFile `xml:"versioning>snapshotVersions>snapshotVersion"`
}

func (m *SnapshotMetadata) IsReferenced(artifactID string, build SnapshotBuild, filename string) bool {
	if build == m.Snapshot { // Maven resolves every file of this build when snapshotVersions is empty
		return true
	}
	return slices.ContainsFunc(m.Files, func(file snapshotFile) bool {
		name := file.name(artifactID)
		return filename == name || strings.HasPrefix(filename, name+".") // signatures like .asc belong to the file
	})
}

func ParseSnapshotMetadata(r io.Reader) (*SnapshotMetadata, error) {
	var m SnapshotMetadata
	dec := xml.NewDecoder(r)
	dec.CharsetReader = charset.NewReaderLabel
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

var snapshotBuildPattern = regexp.MustCompile(`^(\d{8}\.\d{6})-(\d+)[-.]`)

func ParseSnapshotBuild(artifactID, version, filename string) (SnapshotBuild, bool) {
	rest, ok := strings.CutPrefix(filename, artifactID+"-"+strings.TrimSuffix(version, "-SNAPSHOT")+"-")
	if !ok {
		return SnapshotBuild{}, false
	}
	m := snapshotBuildPattern.FindStringSubmatch(rest)
	if m == nil {
		return SnapshotBuild{}, false
	}
	number, err := strconv.Atoi(m[2])
	return SnapshotBuild{Timestamp: m[1], Number: number}, err == nil
}
