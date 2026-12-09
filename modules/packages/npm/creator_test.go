// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package npm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"slices"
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
		b, _ := json.Marshal(packageUpload{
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
		})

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
	})

	t.Run("Limits", func(t *testing.T) {
		upload := &packageUpload{
			PackageMetadata: PackageMetadata{
				DistTags: map[string]string{},
				Versions: map[string]*PackageMetadataVersion{
					packageVersion: {
						Name:       packageFullName,
						Version:    packageVersion,
						Readme:     strings.Repeat("a", maxReadmeSize+1),
						Repository: Repository{URL: repository.URL, Directory: strings.Repeat("a", maxRepositoryDirectoryLength+1)},
						Dist:       PackageDistribution{Integrity: integrity},
					},
				},
			},
			Attachments: map[string]*PackageAttachment{"foo": {Data: data}},
		}
		for i := range maxUploadDistTags {
			upload.DistTags[fmt.Sprintf("tag%d", i)] = packageVersion
		}

		p, err := parseUploadPackage(upload)
		require.NoError(t, err)
		assert.Len(t, p.Metadata.Readme, maxReadmeSize)
		assert.Equal(t, repository.URL, p.Metadata.Repository.URL)
		assert.Empty(t, p.Metadata.Repository.Directory)

		upload.DistTags["latest"] = packageVersion
		_, err = parseUploadPackage(upload)
		assert.EqualError(t, err, "too many dist-tags")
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
func buildTarball(files map[string]string) []byte {
	return test.WriteTarCompression(gzip.NewWriter, files).Bytes()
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

	t.Run("repeated package.json", func(t *testing.T) {
		build := func(manifests ...string) []byte {
			var buf bytes.Buffer
			gw := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gw)
			for _, manifest := range manifests {
				hdr := &tar.Header{Name: "package/package.json", Mode: 0o600, Size: int64(len(manifest))}
				if manifest == "" {
					hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, "other.json"
				}
				_ = tw.WriteHeader(hdr)
				_, _ = tw.Write([]byte(manifest))
			}
			_ = tw.Close()
			_ = gw.Close()
			return buf.Bytes()
		}

		_, hasInstaller := inspectTarball(build(`{"scripts":{"install":"noop"}}`, `{"scripts":{"test":"noop"}}`))
		assert.False(t, hasInstaller)
		_, hasInstaller = inspectTarball(build(`{"scripts":{"install":"noop"}}`, ""))
		assert.True(t, hasInstaller)

		manifest := `{"gypfile":[` + strings.Repeat(`{"":0},`, 1000) + `0]}`
		single := build(manifest)
		repeated := build(slices.Repeat([]string{manifest}, 50)...)
		allocsSingle := testing.AllocsPerRun(1, func() { inspectTarball(single) })
		allocsRepeated := testing.AllocsPerRun(1, func() { inspectTarball(repeated) })
		assert.Less(t, allocsRepeated, 2*allocsSingle)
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
		body := fmt.Sprintf(`{"name":%q,"versions":{"1.0.0":{"deprecated":"gone"},"1.0.1":{"deprecated":""},"1.0.2":{},"1.0.3":null}}`, pkg)
		p, dep, err := ParseUpload(strings.NewReader(body))
		require.NoError(t, err)
		assert.Nil(t, p)
		require.NotNil(t, dep)
		assert.Equal(t, map[string]string{"1.0.0": "gone", "1.0.1": ""}, dep.Versions)
	})
}

func base64Sha512(data []byte) string {
	h := sha512.Sum512(data)
	return base64.StdEncoding.EncodeToString(h[:])
}
