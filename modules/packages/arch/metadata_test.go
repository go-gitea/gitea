// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package arch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"

	"gitea.dev/modules/packages"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/ulikunitz/xz"
)

const (
	packageName        = "gitea"
	packageVersion     = "1.0.1"
	packageDescription = "Package Description"
	packageProjectURL  = "https://gitea.com"
	packagePackager    = "KN4CK3R <packager@gitea.com>"
)

func createPKGINFOContent(name, version string) []byte {
	return []byte(`pkgname = ` + name + `
pkgbase = ` + name + `
pkgver = ` + version + `
pkgdesc = ` + packageDescription + `
url = ` + packageProjectURL + `
# comment
group=group
builddate = 1678834800
size = 123456
arch = x86_64
license = MIT
packager = ` + packagePackager + `
depend = common
xdata = value
depend = gitea
provides = common
provides = gitea
optdepend = hex
replaces = gogs
checkdepend = common
makedepend = cmake
conflict = ninja
backup = usr/bin/paket1`)
}

func TestParsePackage(t *testing.T) {
	createPackage := func(compression string, files map[string]string) *bytes.Reader {
		return bytes.NewReader(test.WriteTarCompression(func(w io.Writer) (cw io.WriteCloser) {
			switch compression {
			case "zst":
				cw, _ = zstd.NewWriter(w)
			case "xz":
				cw, _ = xz.NewWriter(w)
			case "gz":
				cw = gzip.NewWriter(w)
			}
			return cw
		}, files).Bytes())
	}

	t.Run("FileTypes", func(t *testing.T) {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		metadata := createPKGINFOContent(packageName, packageVersion)
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: ".PKGINFO", Typeflag: tar.TypeReg, Size: int64(len(metadata))}))
		_, err := tw.Write(metadata)
		require.NoError(t, err)

		for _, header := range []tar.Header{
			{Name: "usr/lib/", Typeflag: tar.TypeDir},
			{Name: "usr/lib/libexample.so.1", Typeflag: tar.TypeReg},
			{Name: "usr/lib/libexample.so", Typeflag: tar.TypeSymlink, Linkname: "libexample.so.1"},
			{Name: "usr/lib/libexample-hardlink.so", Typeflag: tar.TypeLink, Linkname: "usr/lib/libexample.so.1"},
			{Name: "usr/lib/link\nname", Typeflag: tar.TypeSymlink, Linkname: "libexample.so.1"},
			{Name: "usr/lib/link\rname", Typeflag: tar.TypeLink, Linkname: "libexample.so.1"},
			{Name: ".BUILDINFO", Typeflag: tar.TypeReg},
			{Name: ".PKGINFO", Typeflag: tar.TypeSymlink, Linkname: "usr/lib/libexample.so.1"},
			{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "metadata"}},
		} {
			require.NoError(t, tw.WriteHeader(&header))
		}
		require.NoError(t, tw.Close())
		require.NoError(t, gw.Close())

		p, err := ParsePackage(bytes.NewReader(buf.Bytes()))
		require.NoError(t, err)
		assert.Equal(t, packageName, p.Name)
		assert.Equal(t, packageVersion, p.Version)
		assert.Equal(t, []string{
			"usr/lib/",
			"usr/lib/libexample.so.1",
			"usr/lib/libexample.so",
			"usr/lib/libexample-hardlink.so",
		}, p.FileMetadata.Files)
	})

	for _, c := range []string{"gz", "xz", "zst"} {
		t.Run(c, func(t *testing.T) {
			t.Run("MissingPKGINFOFile", func(t *testing.T) {
				data := createPackage(c, map[string]string{"dummy.txt": ""})

				pp, err := ParsePackage(data)
				assert.Nil(t, pp)
				assert.ErrorIs(t, err, ErrMissingPKGINFOFile)
			})

			t.Run("DecompressionLimit", func(t *testing.T) {
				defer test.MockVariableValue(&packages.ArchiveDecompressionFloor, 0)()
				pp, err := ParsePackage(createPackage(c, map[string]string{"dummy.txt": strings.Repeat("\x00", 1024*1024)}))
				assert.Nil(t, pp)
				assert.ErrorIs(t, err, packages.ErrContentTooLarge)
			})

			t.Run("InvalidPKGINFOFile", func(t *testing.T) {
				data := createPackage(c, map[string]string{".PKGINFO": ""})

				pp, err := ParsePackage(data)
				assert.Nil(t, pp)
				assert.ErrorIs(t, err, ErrInvalidName)
			})

			t.Run("Valid", func(t *testing.T) {
				data := createPackage(c, map[string]string{
					".PKGINFO":               string(createPKGINFOContent(packageName, packageVersion)),
					"usr/share/doc/.PKGINFO": "pkgname = other",
					"/test/dummy.txt":        "",
					"usr/lib/legit\n\n%FILES%\n/etc/cron.d/x": "", // must not reach the file list
				})

				p, err := ParsePackage(data)
				assert.NoError(t, err)
				assert.NotNil(t, p)

				assert.ElementsMatch(t, []string{"/test/dummy.txt"}, p.FileMetadata.Files)
			})
		})
	}

	t.Run("MultiplePKGINFOFiles", func(t *testing.T) {
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		content := createPKGINFOContent(packageName, packageVersion)
		for range 2 {
			_ = tw.WriteHeader(&tar.Header{Name: ".PKGINFO", Mode: 0o600, Size: int64(len(content))})
			_, _ = tw.Write(content)
		}
		_ = tw.Close()
		_ = gw.Close()

		_, err := ParsePackage(bytes.NewReader(buf.Bytes()))
		assert.ErrorIs(t, err, ErrMultiplePKGINFOFiles)
	})
}

func TestParsePackageInfo(t *testing.T) {
	t.Run("InvalidName", func(t *testing.T) {
		data := createPKGINFOContent("", packageVersion)

		p, err := ParsePackageInfo(bytes.NewReader(data))
		assert.Nil(t, p)
		assert.ErrorIs(t, err, ErrInvalidName)
	})

	t.Run("Regexp", func(t *testing.T) {
		assert.Regexp(t, globalVars().versionPattern, "1.2_3~4+5")
		assert.Regexp(t, globalVars().versionPattern, "1:2_3~4+5")
		assert.NotRegexp(t, globalVars().versionPattern, "a:1.0.0-1")
		assert.NotRegexp(t, globalVars().versionPattern, "0.0.1/1-1")
		assert.NotRegexp(t, globalVars().versionPattern, "1.0.0 -1")
	})

	t.Run("InvalidVersion", func(t *testing.T) {
		data := createPKGINFOContent(packageName, "")

		p, err := ParsePackageInfo(bytes.NewReader(data))
		assert.Nil(t, p)
		assert.ErrorIs(t, err, ErrInvalidVersion)
	})

	t.Run("Valid", func(t *testing.T) {
		data := createPKGINFOContent(packageName, packageVersion)

		p, err := ParsePackageInfo(bytes.NewReader(data))
		assert.NoError(t, err)
		assert.NotNil(t, p)

		assert.Equal(t, packageName, p.Name)
		assert.Equal(t, packageName, p.FileMetadata.Base)
		assert.Equal(t, packageVersion, p.Version)
		assert.Equal(t, packageDescription, p.VersionMetadata.Description)
		assert.Equal(t, packagePackager, p.FileMetadata.Packager)
		assert.Equal(t, packageProjectURL, p.VersionMetadata.ProjectURL)
		assert.ElementsMatch(t, []string{"MIT"}, p.VersionMetadata.Licenses)
		assert.EqualValues(t, 1678834800, p.FileMetadata.BuildDate)
		assert.EqualValues(t, 123456, p.FileMetadata.InstalledSize)
		assert.Equal(t, "x86_64", p.FileMetadata.Architecture)
		assert.ElementsMatch(t, []string{"value"}, p.FileMetadata.XData)
		assert.ElementsMatch(t, []string{"group"}, p.FileMetadata.Groups)
		assert.ElementsMatch(t, []string{"common", "gitea"}, p.FileMetadata.Provides)
		assert.ElementsMatch(t, []string{"common", "gitea"}, p.FileMetadata.Depends)
		assert.ElementsMatch(t, []string{"gogs"}, p.FileMetadata.Replaces)
		assert.ElementsMatch(t, []string{"hex"}, p.FileMetadata.OptDepends)
		assert.ElementsMatch(t, []string{"common"}, p.FileMetadata.CheckDepends)
		assert.ElementsMatch(t, []string{"ninja"}, p.FileMetadata.Conflicts)
		assert.ElementsMatch(t, []string{"cmake"}, p.FileMetadata.MakeDepends)
		assert.ElementsMatch(t, []string{"usr/bin/paket1"}, p.FileMetadata.Backup)
	})
}

// TestParsePackageTooManyFiles ensures the accumulated file list is bounded to prevent
// metadata amplification from a package with a huge number of (tiny) file entries.
func TestParsePackageTooManyFiles(t *testing.T) {
	defer test.MockVariableValue(&maxFileEntries, 3)()
	buf := test.WriteTarCompression(gzip.NewWriter, map[string]string{
		"file1":    "content1",
		".PKGINFO": string(createPKGINFOContent(packageName, packageVersion)),
	})
	_, err := ParsePackage(bytes.NewReader(buf.Bytes()))
	assert.NoError(t, err)

	buf = test.WriteTarCompression(gzip.NewWriter, map[string]string{
		"file1":    "content1",
		"file2":    "content2",
		"file3":    "content3",
		"file4":    "content4",
		".PKGINFO": string(createPKGINFOContent(packageName, packageVersion)),
	})
	_, err = ParsePackage(bytes.NewReader(buf.Bytes()))
	assert.ErrorIs(t, err, util.ErrInvalidArgument)
}
