// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package npm

import "strings"

// TagProperty is the name of the property for tag management
const TagProperty = "npm.tag"

// Metadata represents the metadata of a npm package
type Metadata struct {
	Scope                   string            `json:"scope,omitempty"`
	Name                    string            `json:"name,omitempty"`
	Description             string            `json:"description,omitempty"`
	Author                  string            `json:"author,omitempty"`
	License                 License           `json:"license,omitempty"`
	ProjectURL              string            `json:"project_url,omitempty"`
	Keywords                []string          `json:"keywords,omitempty"`
	Dependencies            map[string]string `json:"dependencies,omitempty"`
	BundleDependencies      []string          `json:"bundleDependencies,omitempty"`
	DevelopmentDependencies map[string]string `json:"development_dependencies,omitempty"`
	PeerDependencies        map[string]string `json:"peer_dependencies,omitempty"`
	PeerDependenciesMeta    map[string]any    `json:"peer_dependencies_meta,omitempty"`
	OptionalDependencies    map[string]string `json:"optional_dependencies,omitempty"`
	Bin                     map[string]string `json:"bin,omitempty"`
	Readme                  string            `json:"readme,omitempty"`
	Repository              Repository        `json:"repository"`
	HasInstallScript        bool              `json:"has_install_script,omitempty"`
	HasShrinkwrap           bool              `json:"has_shrinkwrap,omitempty"`
	Engines                 map[string]string `json:"engines,omitempty"`
	CPU                     []string          `json:"cpu,omitempty"`
	OS                      []string          `json:"os,omitempty"`
	Libc                    []string          `json:"libc,omitempty"`
	Directories             map[string]string `json:"directories,omitempty"`
	Funding                 any               `json:"funding,omitempty"`
	AcceptDependencies      map[string]string `json:"accept_dependencies,omitempty"`
	Deprecated              string            `json:"deprecated,omitempty"`
	Unity                   *UnityMetadata    `json:"unity,omitempty"`

	GiteaTarballPath string `json:"gitea_tarball_path,omitempty"` // Gitea-internal, fixed at upload because lockfiles pin it
}

// IsUnityPackage reports whether the package should be presented as a Unity package.
// Other npm packages use "displayName" too (VS Code extensions for example), so that field alone
// is not enough: the package must declare an editor version or be named like a Unity package,
// unscoped and in reverse domain notation ("com.example.tools").
func (m *Metadata) IsUnityPackage() bool {
	if m.Unity == nil || m.Scope != "" {
		return false
	}
	return m.Unity.Version != "" || strings.Count(m.Name, ".") >= 2
}

// UnityMetadata holds the package manifest fields of a Unity package. The Unity Package Manager and
// openupm-cli read them from the registry, before the package is downloaded.
// https://docs.unity3d.com/Manual/upm-manifestPkg.html
type UnityMetadata struct {
	DisplayName      string `json:"display_name,omitempty"`
	Version          string `json:"version,omitempty"` // lowest supported editor version, e.g. "2021.3"
	Release          string `json:"release,omitempty"` // update and release of the editor version, e.g. "0f1"
	DocumentationURL string `json:"documentation_url,omitempty"`
	ChangelogURL     string `json:"changelog_url,omitempty"`
	LicensesURL      string `json:"licenses_url,omitempty"`
}
