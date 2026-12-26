// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package composer

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/packages"
	"gitea.dev/modules/test"

	"github.com/dsnet/compress/bzip2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	name        = "gitea/composer-package"
	description = "Package Description"
	readme      = "Package Readme"
	comments    = "Package Comment"
	packageType = "composer-plugin"
	author      = "Gitea Authors"
	email       = "no.reply@gitea.io"
	homepage    = "https://gitea.io"
	license     = "MIT"
)

func buildComposerContent(version string) string {
	return `{
    "name": "` + name + `",
		"version": "` + version + `",
    "description": "` + description + `",
    "type": "` + packageType + `",
    "license": "` + license + `",
    "authors": [
        {
            "name": "` + author + `",
            "email": "` + email + `"
        }
    ],
    "homepage": "` + homepage + `",
    "autoload": {
        "psr-4": {"Gitea\\ComposerPackage\\": "src/"}
    },
    "require": {
        "php": ">=7.2 || ^8.0"
    },
    "conflict": {"gitea/old": "<1.0"},
    "replace": {"gitea/legacy": "self.version"},
    "_comment": "` + comments + `"
}`
}

func TestLicenseUnmarshal(t *testing.T) {
	var l Licenses
	assert.NoError(t, json.NewDecoder(strings.NewReader(`["MIT"]`)).Decode(&l))
	assert.Len(t, l, 1)
	assert.Equal(t, "MIT", l[0])
	assert.NoError(t, json.NewDecoder(strings.NewReader(`"MIT"`)).Decode(&l))
	assert.Len(t, l, 1)
	assert.Equal(t, "MIT", l[0])
}

func TestCommentsUnmarshal(t *testing.T) {
	var c Comments
	assert.NoError(t, json.NewDecoder(strings.NewReader(`["comment"]`)).Decode(&c))
	assert.Len(t, c, 1)
	assert.Equal(t, "comment", c[0])
	assert.NoError(t, json.NewDecoder(strings.NewReader(`"comment"`)).Decode(&c))
	assert.Len(t, c, 1)
	assert.Equal(t, "comment", c[0])
}

func TestBinariesUnmarshal(t *testing.T) {
	for _, bin := range []string{`["bin/script"]`, `"bin/script"`} {
		var metadata Metadata
		require.NoError(t, json.Unmarshal([]byte(`{"bin": `+bin+`}`), &metadata))
		assert.Equal(t, Binaries{"bin/script"}, metadata.Bin)
	}
	assert.Error(t, json.Unmarshal([]byte(`{"bin": {"script": "bin/script"}}`), &Metadata{}))
}

func TestParsePackage(t *testing.T) {
	for _, tc := range []struct {
		name, filename, content string
		expectedError           error
	}{
		{"MissingComposerFile", "dummy.txt", "", ErrMissingComposerFile},
		{"MissingComposerFileInRoot", "sub/sub/composer.json", "", ErrMissingComposerFile},
		{"InvalidComposerFile", "composer.json", "", nil},
		{"InvalidPackageName", "composer.json", "{}", ErrInvalidName},
		{"InvalidPackageVersion", "composer.json", `{"name": "gitea/composer-package", "version": "1.a.3"}`, ErrInvalidVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := test.WriteZipArchive(map[string]string{tc.filename: tc.content}).Bytes()

			cp, err := ParsePackage(bytes.NewReader(data))
			assert.Nil(t, cp)
			if tc.expectedError == nil {
				assert.Error(t, err)
			} else {
				assert.ErrorIs(t, err, tc.expectedError)
			}
		})
	}

	t.Run("InvalidReadmePath", func(t *testing.T) {
		data := test.WriteZipArchive(map[string]string{"composer.json": `{"name": "gitea/composer-package", "readme": "sub/README.md"}`}).Bytes()

		cp, err := ParsePackage(bytes.NewReader(data))
		assert.NoError(t, err)
		assert.NotNil(t, cp)

		assert.Empty(t, cp.Metadata.Readme)
	})

	assertValidPackage := func(t *testing.T, data []byte, version, filename string) {
		cp, err := ParsePackage(bytes.NewReader(data))
		require.NoError(t, err)
		assert.NotNil(t, cp)

		assert.Equal(t, filename, cp.Filename)
		assert.Equal(t, name, cp.Name)
		assert.Equal(t, version, cp.Version)
		assert.Equal(t, description, cp.Metadata.Description)
		assert.Equal(t, readme, cp.Metadata.Readme)
		assert.Len(t, cp.Metadata.Comments, 1)
		assert.Equal(t, comments, cp.Metadata.Comments[0])
		assert.Len(t, cp.Metadata.Authors, 1)
		assert.Equal(t, author, cp.Metadata.Authors[0].Name)
		assert.Equal(t, email, cp.Metadata.Authors[0].Email)
		assert.Equal(t, homepage, cp.Metadata.Homepage)
		assert.Equal(t, packageType, cp.Type)
		assert.Len(t, cp.Metadata.License, 1)
		assert.Equal(t, license, cp.Metadata.License[0])
		assert.Equal(t, map[string]string{"gitea/old": "<1.0"}, cp.Metadata.Conflict)
		assert.Equal(t, map[string]string{"gitea/legacy": "self.version"}, cp.Metadata.Replace)
	}

	t.Run("ValidZip", func(t *testing.T) {
		data := test.WriteZipArchive(map[string]string{"composer.json": buildComposerContent(""), "README.md": readme}).Bytes()
		assertValidPackage(t, data, "", "gitea-composer-package.zip")
	})

	newBzip2Writer := func(w io.Writer) io.WriteCloser {
		bz2Writer, _ := bzip2.NewWriter(w, nil)
		return bz2Writer
	}

	t.Run("ValidTarBz2", func(t *testing.T) {
		data := test.WriteTarCompression(newBzip2Writer, map[string]string{"composer.json": buildComposerContent("1.0"), "README.md": readme}).Bytes()
		assertValidPackage(t, data, "1.0", "gitea-composer-package.1.0.tar.bz2")
	})

	t.Run("ValidTarGz", func(t *testing.T) {
		data := test.WriteTarCompression(func(w io.Writer) io.WriteCloser {
			return gzip.NewWriter(w)
		}, map[string]string{"composer.json": buildComposerContent(""), "README.md": readme}).Bytes()
		assertValidPackage(t, data, "", "gitea-composer-package.tar.gz")
	})

	t.Run("DecompressionLimit", func(t *testing.T) {
		defer test.MockVariableValue(&packages.ArchiveDecompressionFloor, 0)()
		files := map[string]string{"dummy.txt": strings.Repeat("\x00", 1024*1024)}
		for _, data := range [][]byte{
			test.WriteTarCompression(gzip.NewWriter, files).Bytes(),
			test.WriteTarCompression(newBzip2Writer, files).Bytes(),
		} {
			_, err := ParsePackage(bytes.NewReader(data))
			assert.ErrorIs(t, err, packages.ErrContentTooLarge)
		}
	})

	t.Run("ReadmeEncoding", func(t *testing.T) {
		data := test.WriteZipArchive(map[string]string{"composer.json": buildComposerContent(""), "README.md": "🌞🌞"[:6]}).Bytes()
		cp, err := ParsePackage(bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, "🌞 ", cp.Metadata.Readme)
	})
}
