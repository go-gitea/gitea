// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Project settings
var (
	Project = withDefaults(struct {
		ProjectBoardBasicKanbanType []string
		ProjectBoardBugTriageType   []string
	}{}, "project")
)

var defaultProject = Project

func loadProjectFrom(rootCfg ConfigProvider) {
	Project = defaultProject
	mustMapSetting(rootCfg, "project", &Project)
}
