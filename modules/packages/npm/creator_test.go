// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package npm

import (
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePackage(t *testing.T) {
	packageScope := "@scope"
	packageName := "test-package"
	packageFullName := packageScope + "/" + packageName
	packageVersion := "1.0.1-Pre"
	packageTag := "latest"
	packageAuthor := "KN4CK3R"
	packageBin := "gitea"
	packageDescription := "Test Description"
	repository := Repository{
		Type:      "gitea",
		URL:       "http://localhost:3000/gitea/test.git",
		Directory: "packages/test-package",
	}

	dataBytes := buildTarball(map[string]string{
		"package/package.json": `{"name": "@scope/test-package","version": "1.0.1-pre","description": "Test Description","author": "KN4CK3R"}`,
	})
	data := base64.StdEncoding.EncodeToString(dataBytes)
	integrity := "sha512-" + base64Sha512(dataBytes)

	t.Run("InvalidUpload", func(t *testing.T) {
		p, _, err := ParseUpload(bytes.NewReader([]byte{0}))
		assert.Nil(t, p)
		assert.Error(t, err)
	})

	t.Run("InvalidUploadNoData", func(t *testing.T) {
		p, err := parseUploadPackage(&packageUpload{})
		assert.Nil(t, p)
		assert.ErrorIs(t, err, ErrInvalidPackage)
	})

	for _, testCase := range []struct {
		name          string
		names         []string
		expectedError error
	}{
		{"InvalidPackageName", []string{
			" test ", " test", "test ", "te st", "Test", "_test", ".test", "^test", "te^st",
			"te|st", "te)(st", "te'st", "te!st", "te*st", "te~st", "invalid/scope", "@invalid/_name", "@invalid/.name",
		}, ErrInvalidPackageName},
		{"ValidPackageName", []string{
			"test", "@scope/name", "@scope/q", "q", "@scope/package-name", "@scope/package.name", "@scope/package_name",
			"123name", "----", packageFullName,
		}, ErrInvalidPackageVersion},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			for _, name := range testCase.names {
				p, err := parseUploadPackage(&packageUpload{
					PackageMetadata: PackageMetadata{
						ID:   name,
						Name: name,
						Versions: map[string]*PackageMetadataVersion{
							packageVersion: {
								Name: name,
							},
						},
					},
				})
				assert.Nil(t, p)
				assert.ErrorIs(t, err, testCase.expectedError)
			}
		})
	}

	t.Run("InvalidPackageVersion", func(t *testing.T) {
		version := "first-version"
		p, err := parseUploadPackage(&packageUpload{
			PackageMetadata: PackageMetadata{
				ID:   packageFullName,
				Name: packageFullName,
				Versions: map[string]*PackageMetadataVersion{
					version: {
						Name:    packageFullName,
						Version: version,
					},
				},
			},
		})
		assert.Nil(t, p)
		assert.ErrorIs(t, err, ErrInvalidPackageVersion)
	})

	for _, testCase := range []struct {
		name, filename, data, integrity string
		expectedError                   error
	}{
		{"InvalidAttachment", "dummy.tgz", "", "", ErrInvalidAttachment},
		{"InvalidData", fmt.Sprintf("%s-%s.tgz", packageFullName, packageVersion), "/", "", ErrInvalidAttachment},
		{"InvalidIntegrity", fmt.Sprintf("%s-%s.tgz", packageFullName, packageVersion), data, "sha512-test==", ErrInvalidIntegrity},
		{"InvalidIntegrity2", fmt.Sprintf("%s-%s.tgz", packageFullName, packageVersion), base64.StdEncoding.EncodeToString([]byte("data")), integrity, ErrInvalidIntegrity},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			b, _ := json.Marshal(packageUpload{
				PackageMetadata: PackageMetadata{
					ID:   packageFullName,
					Name: packageFullName,
					Versions: map[string]*PackageMetadataVersion{
						packageVersion: {
							Name:    packageFullName,
							Version: packageVersion,
							Dist: PackageDistribution{
								Integrity: testCase.integrity,
							},
						},
					},
				},
				Attachments: map[string]*PackageAttachment{
					testCase.filename: {
						Data: testCase.data,
					},
				},
			})

			p, _, err := ParseUpload(bytes.NewReader(b))
			assert.Nil(t, p)
			assert.ErrorIs(t, err, testCase.expectedError)
		})
	}

	t.Run("Valid", func(t *testing.T) {
		filename := fmt.Sprintf("%s-%s.tgz", packageFullName, packageVersion)
		upload := packageUpload{
			PackageMetadata: PackageMetadata{
				ID:   packageFullName,
				Name: packageFullName,
				DistTags: map[string]string{
					packageTag: packageVersion,
				},
				Versions: map[string]*PackageMetadataVersion{
					packageVersion: {
						Name:        packageFullName,
						Version:     packageVersion,
						Description: packageDescription,
						Author:      User{Name: packageAuthor},
						License:     "MIT",
						Homepage:    "https://gitea.io/",
						Readme:      packageDescription,
						Dependencies: map[string]string{
							"package": "1.2.0",
						},
						Bin: map[string]string{
							"bin": packageBin,
						},
						Dist: PackageDistribution{
							Integrity: integrity,
						},
						Repository: repository,
					},
				},
			},
			Attachments: map[string]*PackageAttachment{
				filename: {
					Data: data,
				},
				packageFullName + "-" + packageVersion + ".sigstore": {
					Data: "{}",
				},
			},
		}

		b, _ := json.Marshal(upload)
		p, _, err := ParseUpload(bytes.NewReader(b))
		assert.NotNil(t, p)
		assert.NoError(t, err)

		assert.Equal(t, packageFullName, p.Name)
		assert.Equal(t, packageVersion, p.Version)
		assert.Equal(t, []string{packageTag}, p.DistTags)
		assert.Equal(t, strings.ToLower(fmt.Sprintf("%s-%s.tgz", packageName, packageVersion)), p.Filename)
		assert.Equal(t, fmt.Sprintf("%s/-/%s-%s.tgz", packageFullName, packageName, packageVersion), p.Metadata.GiteaTarballPath)
		b, _ = base64.StdEncoding.DecodeString(data)
		assert.Equal(t, b, p.Data)
		assert.Equal(t, packageName, p.Metadata.Name)
		assert.Equal(t, packageScope, p.Metadata.Scope)
		assert.Equal(t, packageDescription, p.Metadata.Description)
		assert.Equal(t, packageDescription, p.Metadata.Readme)
		assert.Equal(t, packageAuthor, p.Metadata.Author)
		assert.Equal(t, packageBin, p.Metadata.Bin["bin"])
		assert.Equal(t, "MIT", string(p.Metadata.License))
		assert.Equal(t, "https://gitea.io/", p.Metadata.ProjectURL)
		assert.Contains(t, p.Metadata.Dependencies, "package")
		assert.Equal(t, "1.2.0", p.Metadata.Dependencies["package"])
		assert.Equal(t, repository.Type, p.Metadata.Repository.Type)
		assert.Equal(t, repository.URL, p.Metadata.Repository.URL)
		assert.Equal(t, repository.Directory, p.Metadata.Repository.Directory)

		t.Run("Limits", func(t *testing.T) {
			upload.Versions[packageVersion].Readme = strings.Repeat("a", maxReadmeSize+1)

			pkg, err := parseUploadPackage(&upload)
			require.NoError(t, err)
			assert.Len(t, pkg.Metadata.Readme, maxReadmeSize)

			for index := range maxUploadDistTags {
				upload.DistTags[fmt.Sprintf("tag%d", index)] = packageVersion
			}
			_, err = parseUploadPackage(&upload)
			assert.EqualError(t, err, "too many dist-tags")
		})
	})

	t.Run("Unity", func(t *testing.T) {
		parse := func(packageJSON string) *Package {
			body := `{"name":"com.example.unity","versions":{"1.0.0":` + packageJSON + `},"_attachments":{"com.example.unity-1.0.0.tgz":{"data":"` + data + `"}}}`
			p, _, err := ParseUpload(strings.NewReader(body))
			require.NoError(t, err)
			return p
		}
		dist := `"name":"com.example.unity","version":"1.0.0","dist":{"integrity":"` + integrity + `"}`

		p := parse(`{` + dist + `}`)
		assert.Nil(t, p.Metadata.Unity)

		p = parse(`{` + dist + `,"displayName":"Unity Test","unity":"2021.3","unityRelease":"0f1",
			"documentationUrl":"https://example.com/docs","changelogUrl":"javascript:alert(1)","licensesUrl":"not a url"}`)
		assert.Equal(t, &UnityMetadata{
			DisplayName:      "Unity Test",
			Version:          "2021.3",
			Release:          "0f1",
			DocumentationURL: "https://example.com/docs",
		}, p.Metadata.Unity)
		assert.True(t, p.Metadata.IsUnityPackage())

		// npm does not define these keys, a package which uses them for something else must still publish
		p = parse(`{` + dist + `,"displayName":["x"],"unity":{"a":1},"unityRelease":7,
			"documentationUrl":false,"changelogUrl":null,"licensesUrl":2021.3}`)
		assert.Nil(t, p.Metadata.Unity)

		// values Unity does not document are dropped, the release needs the version
		p = parse(`{` + dist + `,"displayName":"` + strings.Repeat("ä", 200) + `","unity":"2021.3.0f1","unityRelease":"0f1",
			"documentationUrl":"https://example.com/` + strings.Repeat("a", 2048) + `"}`)
		assert.Equal(t, &UnityMetadata{DisplayName: strings.Repeat("ä", 127)}, p.Metadata.Unity)
		p = parse(`{` + dist + `,"unity":"6000.0","unityRelease":"<b>"}`)
		assert.Equal(t, &UnityMetadata{Version: "6000.0"}, p.Metadata.Unity)

		// "displayName" alone does not make a Unity package, the name or the editor version does
		p = parse(`{` + dist + `,"displayName":"Unity Test"}`)
		assert.True(t, p.Metadata.IsUnityPackage())
		for name, expected := range map[string]bool{"vscode-ext": false, "socket.io": false, "@com.example/unity.tools": false} {
			body := `{"name":"` + name + `","versions":{"1.0.0":{"name":"` + name + `","version":"1.0.0","displayName":"Test","dist":{"integrity":"` + integrity + `"}}},"_attachments":{"a.tgz":{"data":"` + data + `"}}}`
			p, _, err := ParseUpload(strings.NewReader(body))
			require.NoError(t, err)
			assert.NotNil(t, p.Metadata.Unity)
			assert.Equal(t, expected, p.Metadata.IsUnityPackage(), name)
		}
	})

	t.Run("ValidLicenseMap", func(t *testing.T) {
		packageJSON := `{
  "versions": {
		"0.1.1": {
			"name": "dev-null",
			"version": "0.1.1",
			"license": {
				"type": "MIT"
			},
			"dist": {
				"integrity": "sha256-"
			}
		}
	},
	"_attachments": {
		"foo": {
			"data": "AAAA"
		}
	}
}`
		p, _, err := ParseUpload(strings.NewReader(packageJSON))
		require.NoError(t, err)
		require.Equal(t, "MIT", string(p.Metadata.License))
	})

	t.Run("ValidRepositoryAndBinAsString", func(t *testing.T) {
		// npm allows "repository" and "bin" to be plain strings, not only objects.
		packageJSON := `{
  "versions": {
		"0.1.1": {
			"name": "dev-null",
			"version": "0.1.1",
			"bin": "./cli.js",
			"repository": "https://gitea.io/gitea/test.git",
			"dist": {
				"integrity": "sha256-"
			}
		}
	},
	"_attachments": {
		"foo": {
			"data": "AAAA"
		}
	}
}`
		p, _, err := ParseUpload(strings.NewReader(packageJSON))
		require.NoError(t, err)
		require.Equal(t, "https://gitea.io/gitea/test.git", p.Metadata.Repository.URL)
		// a string bin is named after the package
		require.Equal(t, "./cli.js", p.Metadata.Bin["dev-null"])
	})
}

// buildTarball assembles a gzipped tar with the given entries.
func buildTarball(fileGroups ...map[string]string) []byte {
	return test.WriteTarCompression(gzip.NewWriter, fileGroups...).Bytes()
}

func TestInspectTarball(t *testing.T) {
	cases := []struct {
		name                          string
		files                         map[string]string
		wantShrinkwrap, wantInstaller bool
	}{
		{
			name:  "empty",
			files: map[string]string{},
		},
		{
			name:           "shrinkwrap only",
			files:          map[string]string{"package/npm-shrinkwrap.json": "{}"},
			wantShrinkwrap: true,
		},
		{
			name:          "postinstall only",
			files:         map[string]string{"package/package.json": `{"scripts":{"postinstall":"echo hi"}}`},
			wantInstaller: true,
		},
		{
			name:          "preinstall",
			files:         map[string]string{"package/package.json": `{"scripts":{"preinstall":"noop"}}`},
			wantInstaller: true,
		},
		{
			name:          "install",
			files:         map[string]string{"package/package.json": `{"scripts":{"install":"noop"}}`},
			wantInstaller: true,
		},
		{
			name:  "whitespace-only script does not count",
			files: map[string]string{"package/package.json": `{"scripts":{"postinstall":"   "}}`},
		},
		{
			name:  "unrelated lifecycle script ignored",
			files: map[string]string{"package/package.json": `{"scripts":{"test":"jest"}}`},
		},
		{
			name: "both",
			files: map[string]string{
				"package/npm-shrinkwrap.json": "{}",
				"package/package.json":        `{"scripts":{"install":"go"}}`,
			},
			wantShrinkwrap: true,
			wantInstaller:  true,
		},
		{
			name: "nested shrinkwrap ignored",
			files: map[string]string{
				"package/subdir/npm-shrinkwrap.json": "{}",
			},
		},
		{
			name:  "leading ./ prefix stripped",
			files: map[string]string{"./package/npm-shrinkwrap.json": "{}"},
			// npm pack sometimes emits "./package/..." entries.
			wantShrinkwrap: true,
		},
		{
			name:          "gyp file implies node-gyp install",
			files:         map[string]string{"package/binding.gyp": "{}"},
			wantInstaller: true,
		},
		{
			name:  "gypfile false disables gyp install",
			files: map[string]string{"package/binding.gyp": "{}", "package/package.json": `{"gypfile":false}`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := buildTarball(c.files)
			gotShrink, gotInstaller := inspectTarball(data)
			assert.Equal(t, c.wantShrinkwrap, gotShrink, "shrinkwrap")
			assert.Equal(t, c.wantInstaller, gotInstaller, "installScript")
		})
	}

	t.Run("malformed gzip returns false", func(t *testing.T) {
		hasShrinkwrap, hasInstaller := inspectTarball([]byte("not a gzip"))
		assert.False(t, hasShrinkwrap)
		assert.False(t, hasInstaller)
	})

	t.Run("LastManifest", func(t *testing.T) {
		data := buildTarball(
			map[string]string{"package/package.json": `{"scripts":{"install":"noop"}}`},
			map[string]string{"package/package.json": `{}`},
		)
		_, hasInstaller := inspectTarball(data)
		assert.False(t, hasInstaller)
	})

	t.Run("malformed package.json falls through", func(t *testing.T) {
		data := buildTarball(map[string]string{"package/package.json": "{ this is not json"})
		_, hasInstaller := inspectTarball(data)
		assert.False(t, hasInstaller)
	})
}

func TestParseUpload(t *testing.T) {
	pkg := "@scope/test-package"

	t.Run("dispatches deprecate on missing _attachments", func(t *testing.T) {
		body := fmt.Sprintf(`{"name":%q,"versions":{"1.0.0-RC.1":{"deprecated":"gone"},"1.0.1":{"deprecated":""},"1.0.2":{},"1.0.3":null}}`, pkg)
		p, dep, err := ParseUpload(strings.NewReader(body))
		require.NoError(t, err)
		assert.Nil(t, p)
		require.NotNil(t, dep)
		assert.Equal(t, map[string]string{"1.0.0-rc.1": "gone", "1.0.1": ""}, dep.Versions)
	})
}

func base64Sha512(data []byte) string {
	h := sha512.Sum512(data)
	return base64.StdEncoding.EncodeToString(h[:])
}
