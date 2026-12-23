// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package npm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"gitea.dev/modules/json"
	"gitea.dev/modules/jsonlimit"
	"gitea.dev/modules/util"
	"gitea.dev/modules/validation"

	"github.com/hashicorp/go-version"
)

var (
	// ErrInvalidPackage indicates an invalid package
	ErrInvalidPackage = util.NewInvalidArgumentErrorf("package is invalid")
	// ErrInvalidPackageName indicates an invalid name
	ErrInvalidPackageName = util.NewInvalidArgumentErrorf("package name is invalid")
	// ErrInvalidPackageVersion indicates an invalid version
	ErrInvalidPackageVersion = util.NewInvalidArgumentErrorf("package version is invalid")
	// ErrInvalidAttachment indicates a invalid attachment
	ErrInvalidAttachment = util.NewInvalidArgumentErrorf("package attachment is invalid")
	// ErrInvalidIntegrity indicates an integrity validation error
	ErrInvalidIntegrity = util.NewInvalidArgumentErrorf("failed to validate integrity")
)

const (
	maxUploadDistTags = 16 // each tag costs a transaction, "npm publish" only sets one of them ("latest" or --tag)
	maxReadmeSize     = 1024 * 1024
)

const RegexpNamePart = `[a-z0-9-][a-z0-9-._]*`

var nameMatch = sync.OnceValue(func() *regexp.Regexp {
	// either "@scope/pkg" or "pkg", where "scope" and "pkg" are RegexpNamePart
	return regexp.MustCompile(`^(@` + RegexpNamePart + `/)?` + RegexpNamePart + `$`)
})

// Package represents a npm package
type Package struct {
	Name     string
	Version  string
	DistTags []string
	Metadata Metadata
	Filename string
	Data     []byte
}

// PackageMetadata https://github.com/npm/registry/blob/master/docs/REGISTRY-API.md#package
type PackageMetadata struct {
	ID             string                             `json:"_id"`
	Name           string                             `json:"name"`
	Description    string                             `json:"description"`
	DistTags       map[string]string                  `json:"dist-tags,omitempty"`
	Versions       map[string]*PackageMetadataVersion `json:"versions"`
	Readme         string                             `json:"readme,omitempty"`
	Maintainers    []User                             `json:"maintainers,omitempty"`
	Time           map[string]time.Time               `json:"time,omitempty"`
	Homepage       string                             `json:"homepage,omitempty"`
	Keywords       []string                           `json:"keywords,omitempty"`
	Repository     Repository                         `json:"repository,omitzero"`
	Author         User                               `json:"author"`
	ReadmeFilename string                             `json:"readmeFilename,omitempty"`
	Users          map[string]bool                    `json:"users,omitempty"`
	License        License                            `json:"license,omitempty"`
}

type License string

func (l *License) UnmarshalJSON(data []byte) error {
	switch data[0] {
	case '"':
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*l = License(value)
	case '{':
		var values map[string]any
		if err := json.Unmarshal(data, &values); err != nil {
			return err
		}
		value, _ := values["type"].(string)
		*l = License(value)
	}
	return nil
}

// PackageMetadataVersion documentation: https://github.com/npm/registry/blob/master/docs/REGISTRY-API.md#version
// PackageMetadataVersion response: https://github.com/npm/registry/blob/master/docs/responses/package-metadata.md#abbreviated-version-object
type PackageMetadataVersion struct {
	ID                   string              `json:"_id"`
	Name                 string              `json:"name"`
	Version              string              `json:"version"`
	Description          string              `json:"description"`
	Author               User                `json:"author"`
	Homepage             string              `json:"homepage,omitempty"`
	License              License             `json:"license,omitempty"`
	Repository           Repository          `json:"repository,omitzero"`
	Keywords             []string            `json:"keywords,omitempty"`
	Dependencies         map[string]string   `json:"dependencies,omitempty"`
	BundleDependencies   []string            `json:"bundleDependencies,omitempty"`
	DevDependencies      map[string]string   `json:"devDependencies,omitempty"`
	PeerDependencies     map[string]string   `json:"peerDependencies,omitempty"`
	PeerDependenciesMeta map[string]any      `json:"peerDependenciesMeta,omitempty"`
	Bin                  Bin                 `json:"bin,omitempty"`
	OptionalDependencies map[string]string   `json:"optionalDependencies,omitempty"`
	Readme               string              `json:"readme,omitempty"`
	Dist                 PackageDistribution `json:"dist"`
	Maintainers          []User              `json:"maintainers,omitempty"`
	HasInstallScript     bool                `json:"hasInstallScript,omitempty"`
	HasShrinkwrap        bool                `json:"_hasShrinkwrap,omitempty"`
	Engines              map[string]string   `json:"engines,omitempty"`
	CPU                  []string            `json:"cpu,omitempty"`
	OS                   []string            `json:"os,omitempty"`
	Libc                 []string            `json:"libc,omitempty"`
	Directories          map[string]string   `json:"directories,omitempty"`
	Funding              any                 `json:"funding,omitempty"`
	AcceptDependencies   map[string]string   `json:"acceptDependencies,omitempty"`
	Deprecated           string              `json:"deprecated,omitempty"`

	// Unity package manifest fields, https://docs.unity3d.com/Manual/upm-manifestPkg.html
	DisplayName      UnityString `json:"displayName,omitempty"`
	Unity            UnityString `json:"unity,omitempty"`
	UnityRelease     UnityString `json:"unityRelease,omitempty"`
	DocumentationURL UnityString `json:"documentationUrl,omitempty"`
	ChangelogURL     UnityString `json:"changelogUrl,omitempty"`
	LicensesURL      UnityString `json:"licensesUrl,omitempty"`
}

// UnityString is a field of the Unity package manifest. npm does not define these keys, so the
// package.json of any other package may use them with any type: everything but a string is ignored
// instead of failing the upload.
type UnityString string

func (s *UnityString) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err == nil {
		*s = UnityString(value)
	}
	return nil
}

const (
	maxUnityDisplayNameSize = 255
	maxUnityURLSize         = 2048
)

var (
	// "<MAJOR>.<MINOR>", e.g. "2021.3" or "6000.0"
	unityVersionMatch = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\d{1,9}\.\d{1,9}$`)
	})
	// "<UPDATE><RELEASE>", e.g. "0b4" or "11f1"
	unityReleaseMatch = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\d{1,9}[a-z]\d{1,9}[a-z0-9]{0,8}$`)
	})
)

// unityMetadata returns the Unity fields of a published version, nil if it has none.
// Every package of the registry can set them, and clients parse them for the whole registry listing,
// so values that are not what Unity documents are dropped.
func (meta *PackageMetadataVersion) unityMetadata() *UnityMetadata {
	validURL := func(s UnityString) string {
		if len(s) > maxUnityURLSize || !validation.IsValidURL(string(s)) {
			return ""
		}
		return string(s)
	}
	unity := UnityMetadata{
		DisplayName:      util.TruncateStringBytes(string(meta.DisplayName), maxUnityDisplayNameSize),
		DocumentationURL: validURL(meta.DocumentationURL),
		ChangelogURL:     validURL(meta.ChangelogURL),
		LicensesURL:      validURL(meta.LicensesURL),
	}
	if unityVersionMatch().MatchString(string(meta.Unity)) {
		unity.Version = string(meta.Unity)
		// Unity ignores the release without the version
		if unityReleaseMatch().MatchString(string(meta.UnityRelease)) {
			unity.Release = string(meta.UnityRelease)
		}
	}
	if unity == (UnityMetadata{}) {
		return nil
	}
	return &unity
}

// PackageDistribution https://github.com/npm/registry/blob/master/docs/REGISTRY-API.md#version
type PackageDistribution struct {
	Integrity string `json:"integrity"`
	Shasum    string `json:"shasum"`
	Tarball   string `json:"tarball"`
}

type PackageSearch struct {
	Objects []*PackageSearchObject `json:"objects"`
	Total   int64                  `json:"total"`
}

type PackageSearchObject struct {
	Package *PackageSearchPackage `json:"package"`
}

type PackageSearchPackage struct {
	Scope       string                     `json:"scope"`
	Name        string                     `json:"name"`
	Version     string                     `json:"version"`
	Date        time.Time                  `json:"date"`
	Description string                     `json:"description"`
	Author      User                       `json:"author"`
	Publisher   User                       `json:"publisher"`
	Maintainers []User                     `json:"maintainers"`
	Keywords    []string                   `json:"keywords,omitempty"`
	Links       *PackageSearchPackageLinks `json:"links"`
}

type PackageSearchPackageLinks struct {
	Registry   string `json:"npm"`
	Homepage   string `json:"homepage,omitempty"`
	Repository string `json:"repository,omitempty"`
}

// User https://github.com/npm/registry/blob/master/docs/REGISTRY-API.md#package
type User struct {
	Username string `json:"username,omitempty"`
	Name     string `json:"name"`
	Email    string `json:"email,omitempty"`
	URL      string `json:"url,omitempty"`
}

// UnmarshalJSON is needed because User objects can be strings or objects
func (u *User) UnmarshalJSON(data []byte) error {
	switch data[0] {
	case '"':
		if err := json.Unmarshal(data, &u.Name); err != nil {
			return err
		}
	case '{':
		var tmp struct {
			Username string `json:"username"`
			Name     string `json:"name"`
			Email    string `json:"email"`
			URL      string `json:"url"`
		}
		if err := json.Unmarshal(data, &tmp); err != nil {
			return err
		}
		u.Username = tmp.Username
		u.Name = tmp.Name
		u.Email = tmp.Email
		u.URL = tmp.URL
	}
	return nil
}

// Repository https://docs.npmjs.com/cli/v11/configuring-npm/package-json#repository
type Repository struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	Directory string `json:"directory,omitempty"`
}

// UnmarshalJSON is needed because the repository field can be a string or an object.
func (r *Repository) UnmarshalJSON(data []byte) error {
	switch data[0] {
	case '"':
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		r.URL = value
	case '{':
		type repositoryAlias Repository // avoid recursion into this method
		var value repositoryAlias
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*r = Repository(value)
	}
	return nil
}

// Bin maps command names to executable files. npm also allows a single string,
// in which case the command is named after the package (resolved in parseUploadPackage).
type Bin map[string]string

// UnmarshalJSON is needed because the bin field can be a string or an object.
func (b *Bin) UnmarshalJSON(data []byte) error {
	switch data[0] {
	case '"':
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*b = Bin{"": value}
	case '{':
		var value map[string]string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*b = value
	}
	return nil
}

// PackageAttachment https://github.com/npm/registry/blob/master/docs/REGISTRY-API.md#package
type PackageAttachment struct {
	ContentType string `json:"content_type"`
	Data        string `json:"data"`
	Length      int    `json:"length"`
}

type packageUpload struct {
	PackageMetadata
	Attachments map[string]*PackageAttachment `json:"_attachments"`
}

// ParseUpload decodes a npm PUT body. Exactly one of the returned pointers
// is non-nil on success; a body without `_attachments` is a deprecate request,
// otherwise it is a "publish".
func ParseUpload(r io.Reader) (*Package, *PackageDeprecation, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, nil, err
	}
	var upload packageUpload
	if err := json.Unmarshal(body, &upload); err != nil {
		return nil, nil, err
	}
	if len(upload.Attachments) == 0 {
		dep, err := parseUploadDeprecation(&upload, body)
		return nil, dep, err
	}
	p, err := parseUploadPackage(&upload)
	return p, nil, err
}

// parseUploadPackage builds a Package from a decoded publish body.
func parseUploadPackage(upload *packageUpload) (*Package, error) {
	if len(upload.DistTags) > maxUploadDistTags {
		return nil, util.NewInvalidArgumentErrorf("too many dist-tags")
	}

	for _, meta := range upload.Versions {
		if !validateName(meta.Name) {
			return nil, ErrInvalidPackageName
		}

		v, err := version.NewSemver(meta.Version)
		if err != nil {
			return nil, ErrInvalidPackageVersion
		}

		scope := ""
		name := meta.Name
		nameParts := strings.SplitN(meta.Name, "/", 2)
		if len(nameParts) == 2 {
			scope = nameParts[0]
			name = nameParts[1]
		}

		if !validation.IsValidURL(meta.Homepage) {
			meta.Homepage = ""
		}

		meta.Readme = util.TruncateStringBytes(meta.Readme, maxReadmeSize)

		// A string "bin" means a single executable named after the package.
		if cmd, ok := meta.Bin[""]; ok && len(meta.Bin) == 1 {
			meta.Bin = Bin{name: cmd}
		}

		p := &Package{
			Name:     meta.Name,
			Version:  v.String(),
			DistTags: util.KeysOfMap(upload.DistTags),
			Metadata: Metadata{
				Scope:                   scope,
				Name:                    name,
				Description:             meta.Description,
				Author:                  meta.Author.Name,
				License:                 meta.License,
				ProjectURL:              meta.Homepage,
				Keywords:                meta.Keywords,
				Dependencies:            meta.Dependencies,
				BundleDependencies:      meta.BundleDependencies,
				DevelopmentDependencies: meta.DevDependencies,
				PeerDependencies:        meta.PeerDependencies,
				PeerDependenciesMeta:    meta.PeerDependenciesMeta,
				OptionalDependencies:    meta.OptionalDependencies,
				Bin:                     meta.Bin,
				Readme:                  meta.Readme,
				Repository:              meta.Repository,
				Engines:                 meta.Engines,
				CPU:                     meta.CPU,
				OS:                      meta.OS,
				Libc:                    meta.Libc,
				Directories:             meta.Directories,
				Funding:                 meta.Funding,
				AcceptDependencies:      meta.AcceptDependencies,
				Deprecated:              meta.Deprecated,
				Unity:                   meta.unityMetadata(),
			},
		}

		filename := fmt.Sprintf("%s-%s.tgz", name, p.Version)
		p.Filename = strings.ToLower(filename)
		p.Metadata.GiteaTarballPath = util.PathEscapeSegments(p.Name) + "/-/" + url.PathEscape(filename) // canonical URL clients derive from name and version, file lookups ignore case

		attachment := upload.Attachments[meta.Name+"-"+meta.Version+".tgz"] // not the sigstore bundle of `npm publish --provenance`
		if attachment == nil && len(upload.Attachments) == 1 {
			for _, a := range upload.Attachments {
				attachment = a
			}
		}
		if attachment == nil || len(attachment.Data) == 0 {
			return nil, ErrInvalidAttachment
		}

		data, err := base64.StdEncoding.DecodeString(attachment.Data)
		if err != nil {
			return nil, ErrInvalidAttachment
		}
		p.Data = data

		integrity := strings.SplitN(meta.Dist.Integrity, "-", 2)
		if len(integrity) != 2 {
			return nil, ErrInvalidIntegrity
		}
		integrityHash, err := base64.StdEncoding.DecodeString(integrity[1])
		if err != nil {
			return nil, ErrInvalidIntegrity
		}
		var hash []byte
		switch integrity[0] {
		case "sha1":
			tmp := sha1.Sum(data)
			hash = tmp[:]
		case "sha512":
			tmp := sha512.Sum512(data)
			hash = tmp[:]
		}
		if !bytes.Equal(integrityHash, hash) {
			return nil, ErrInvalidIntegrity
		}

		p.Metadata.HasShrinkwrap, p.Metadata.HasInstallScript = inspectTarball(data)

		return p, nil
	}

	return nil, ErrInvalidPackage
}

// maxNpmTarballScanBytes caps the decompressed tarball bytes inspectTarball
// will read; defends against gzip bombs.
const maxNpmTarballScanBytes = int64(32 * 1024 * 1024) // 32 MiB

// maxNpmPackageJSONBytes caps the package.json bytes decoded from the tarball.
const maxNpmPackageJSONBytes = int64(1 * 1024 * 1024) // 1 MiB

// inspectTarball trusts the tarball over the client's packument, read errors yield zero values to not block publishing
func inspectTarball(data []byte) (hasShrinkwrap, hasInstallScript bool) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return false, false
	}
	defer gr.Close()

	var hasGypFile bool
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
		Gypfile any               `json:"gypfile"`
	}
	var packageJSON bytes.Buffer
	tr := tar.NewReader(io.LimitReader(gr, maxNpmTarballScanBytes))
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		// npm pack puts files under a single root directory (usually "package/").
		name := strings.TrimPrefix(hdr.Name, "./")
		if hdr.Typeflag != tar.TypeReg || strings.Count(name, "/") != 1 {
			continue
		}
		switch {
		case strings.HasSuffix(name, "/npm-shrinkwrap.json"):
			hasShrinkwrap = true
		case strings.HasSuffix(name, ".gyp"):
			hasGypFile = true
		case strings.HasSuffix(name, "/package.json"):
			packageJSON.Reset() // extraction uses the last occurrence of a repeated entry
			_, _ = packageJSON.ReadFrom(io.LimitReader(tr, maxNpmPackageJSONBytes+1))
		}
	}
	_ = jsonlimit.DecodeWithLimit(&packageJSON, maxNpmPackageJSONBytes, &pkg)
	// npm publish adds "install": "node-gyp rebuild" for a root *.gyp file to the manifest, but not to the tarball
	return hasShrinkwrap, strings.TrimSpace(pkg.Scripts["preinstall"]+pkg.Scripts["install"]+pkg.Scripts["postinstall"]) != "" || hasGypFile && pkg.Gypfile != false
}

func validateName(name string) bool {
	if strings.TrimSpace(name) != name {
		return false
	}
	if len(name) == 0 || len(name) > 214 {
		return false
	}
	return nameMatch().MatchString(name)
}

// PackageDeprecation is the result of parsing an npm deprecate request body.
// Versions maps a lower-case version string to its deprecation message; an empty message
// means "undeprecate".
type PackageDeprecation struct {
	PackageName string
	Versions    map[string]string
}

// parseUploadDeprecation builds a PackageDeprecation from a body with no
// `_attachments`. Only versions whose object explicitly contained a
// `deprecated` key are emitted, so a subset PUT cannot silently undeprecate
// versions it omitted. An empty string still means "undeprecate".
func parseUploadDeprecation(upload *packageUpload, body []byte) (*PackageDeprecation, error) {
	if !validateName(upload.Name) {
		return nil, ErrInvalidPackageName
	}
	var raw struct {
		Versions map[string]map[string]any `json:"versions"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	d := &PackageDeprecation{
		PackageName: upload.Name,
		Versions:    make(map[string]string, len(raw.Versions)),
	}
	for v, meta := range upload.Versions {
		if meta == nil {
			continue
		}
		if _, ok := raw.Versions[v]["deprecated"]; !ok {
			continue
		}
		d.Versions[strings.ToLower(v)] = meta.Deprecated
	}
	return d, nil
}
