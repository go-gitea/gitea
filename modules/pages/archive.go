// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Package pages contains common Gitea Pages content handling.
package pages

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"gitea.dev/modules/setting"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var (
	// ErrInvalidArchive reports malformed gzip or TAR data.
	ErrInvalidArchive = errors.New("invalid pages archive")
	// ErrArchiveTooLarge reports a resource limit violation.
	ErrArchiveTooLarge = errors.New("pages archive exceeds its limit")
	// ErrArchivePath reports an unsafe or conflicting path.
	ErrArchivePath = errors.New("invalid pages archive path")
	// ErrArchiveEntry reports an unsupported or conflicting entry.
	ErrArchiveEntry = errors.New("invalid pages archive entry")
	// ErrArchiveSymlink reports an unsafe relative symlink.
	ErrArchiveSymlink = errors.New("invalid pages archive symlink")
)

// IsArchiveValidationError distinguishes rejected content from storage failures.
func IsArchiveValidationError(err error) bool {
	return errors.Is(err, ErrInvalidArchive) || errors.Is(err, ErrArchiveTooLarge) || errors.Is(err, ErrArchivePath) ||
		errors.Is(err, ErrArchiveEntry) || errors.Is(err, ErrArchiveSymlink)
}

// Limits contains the resource and path safety bounds for Pages content.
type Limits struct {
	MaxCompressedBytes int64
	MaxTarBytes        int64
	MaxSiteBytes       int64
	MaxFileBytes       int64
	MaxEntries         int
	MaxPathBytes       int
	MaxPathDepth       int
	MaxSymlinkDepth    int
}

// ConfiguredLimits includes space for TAR headers and padding in addition to file data.
func ConfiguredLimits() Limits {
	return Limits{
		MaxCompressedBytes: setting.Pages.MaxTarGzSize,
		MaxTarBytes:        setting.Pages.MaxSiteSize + int64(setting.Pages.MaxEntries)*4096 + 1024*1024,
		MaxSiteBytes:       setting.Pages.MaxSiteSize,
		MaxFileBytes:       setting.Pages.MaxFileSize,
		MaxEntries:         setting.Pages.MaxEntries,
		MaxPathBytes:       1024,
		MaxPathDepth:       32,
		MaxSymlinkDepth:    32,
	}
}

func (l Limits) valid() bool {
	return l.MaxCompressedBytes > 0 && l.MaxTarBytes > 0 && l.MaxSiteBytes > 0 && l.MaxFileBytes > 0 &&
		l.MaxEntries > 0 && l.MaxPathBytes > 0 && l.MaxPathDepth > 0 && l.MaxSymlinkDepth > 0
}

func archiveReadError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, ErrArchiveTooLarge) {
		return ErrArchiveTooLarge
	}
	return fmt.Errorf("%w: %w", ErrInvalidArchive, err)
}

// ValidateArchive checks one complete gzip stream containing one TAR archive and returns its lowercase SHA-256 digest.
func ValidateArchive(ctx context.Context, r io.Reader, limits Limits) (string, error) {
	if !limits.valid() || r == nil {
		return "", fmt.Errorf("%w: invalid limits or reader", ErrInvalidArchive)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	digest := sha256.New()
	compressed := bufio.NewReader(&boundedReader{ctx: ctx, r: io.TeeReader(r, digest), remaining: limits.MaxCompressedBytes})
	gz, err := gzip.NewReader(compressed)
	if err != nil {
		return "", archiveReadError(ctx, fmt.Errorf("gzip header: %w", err))
	}
	defer gz.Close()
	gz.Multistream(false)
	tarBody := &boundedReader{ctx: ctx, r: gz, remaining: limits.MaxTarBytes}
	tr := tar.NewReader(tarBody)
	entries := make(map[string]archiveEntry)
	folded := make(map[string]string)
	fold := cases.Fold()
	var siteBytes int64
	hasRegularFile := false
	count := 0
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", archiveReadError(ctx, fmt.Errorf("TAR: %w", err))
		}
		count++
		if count > limits.MaxEntries {
			return "", fmt.Errorf("%w: more than %d entries", ErrArchiveTooLarge, limits.MaxEntries)
		}
		name, ignored, err := normalizePath(hdr.Name, limits)
		if err != nil {
			return "", err
		}
		if ignored {
			if _, err := io.Copy(io.Discard, tr); err != nil {
				return "", archiveReadError(ctx, fmt.Errorf("root entry: %w", err))
			}
			continue
		}
		if strings.HasSuffix(hdr.Name, "/") && hdr.Typeflag != tar.TypeDir {
			return "", fmt.Errorf("%w: non-directory %q has a trailing slash", ErrArchiveEntry, name)
		}
		if name == ".gitea-pages-probe" || strings.HasPrefix(name, ".gitea-pages-probe/") {
			return "", fmt.Errorf("%w: reserved platform path %q", ErrArchivePath, name)
		}
		key := fold.String(norm.NFC.String(name))
		if old, ok := folded[key]; ok {
			return "", fmt.Errorf("%w: path %q conflicts with %q", ErrArchivePath, name, old)
		}
		folded[key] = name
		kind := entryRegular
		switch hdr.Typeflag {
		case tar.TypeReg:
			hasRegularFile = true
			if hdr.Size < 0 || hdr.Size > limits.MaxFileBytes || siteBytes > limits.MaxSiteBytes-hdr.Size {
				return "", fmt.Errorf("%w: file %q exceeds content limits", ErrArchiveTooLarge, name)
			}
			siteBytes += hdr.Size
		case tar.TypeDir:
			kind = entryDirectory
			if hdr.Size != 0 {
				return "", fmt.Errorf("%w: directory %q has data", ErrArchiveEntry, name)
			}
		case tar.TypeSymlink:
			kind = entrySymlink
			if hdr.Size != 0 {
				return "", fmt.Errorf("%w: symlink %q has data", ErrArchiveEntry, name)
			}
			if err := validateLinkTarget(hdr.Linkname, name, limits); err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("%w: unsupported TAR type %d at %q", ErrArchiveEntry, hdr.Typeflag, name)
		}
		entries[name] = archiveEntry{kind: kind, target: hdr.Linkname}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return "", archiveReadError(ctx, fmt.Errorf("TAR entry %q: %w", name, err))
		}
	}
	if !hasRegularFile {
		return "", fmt.Errorf("%w: archive has no website files", ErrArchiveEntry)
	}
	if err := validateParentsAndLinks(entries, limits); err != nil {
		return "", err
	}
	var tail [32 * 1024]byte
	for {
		n, readErr := tarBody.Read(tail[:])
		for _, b := range tail[:n] {
			if b != 0 {
				return "", fmt.Errorf("%w: non-zero data after TAR end", ErrInvalidArchive)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", archiveReadError(ctx, fmt.Errorf("gzip body: %w", readErr))
		}
	}
	if _, err := compressed.ReadByte(); err == nil {
		return "", fmt.Errorf("%w: data after gzip stream", ErrInvalidArchive)
	} else if !errors.Is(err, io.EOF) {
		return "", archiveReadError(ctx, fmt.Errorf("reading after gzip stream: %w", err))
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

type entryKind uint8

const (
	entryRegular entryKind = iota
	entryDirectory
	entrySymlink
)

type archiveEntry struct {
	kind   entryKind
	target string
}

func normalizePath(raw string, limits Limits) (string, bool, error) {
	if raw == "" {
		return "", false, fmt.Errorf("%w: empty path", ErrArchivePath)
	}
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, '\x00') || strings.ContainsRune(raw, '\\') || len(raw) > limits.MaxPathBytes || strings.HasPrefix(raw, "/") || windowsVolume(raw) {
		return "", false, fmt.Errorf("%w: path %q is not a relative POSIX path", ErrArchivePath, raw)
	}
	trimmed := strings.TrimRight(raw, "/")
	if trimmed == "" || trimmed == "." {
		return "", true, nil
	}
	parts := strings.Split(trimmed, "/")
	for len(parts) > 0 && parts[0] == "." {
		parts = parts[1:]
	}
	if len(parts) == 0 {
		return "", true, nil
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || hasControl(part) {
			return "", false, fmt.Errorf("%w: invalid component in %q", ErrArchivePath, raw)
		}
	}
	if len(parts) > limits.MaxPathDepth {
		return "", false, fmt.Errorf("%w: path %q is too deep", ErrArchivePath, raw)
	}
	return strings.Join(parts, "/"), false, nil
}

func windowsVolume(s string) bool {
	return len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':'
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validateLinkTarget(target, name string, limits Limits) error {
	if !utf8.ValidString(target) || target == "" || len(target) > limits.MaxPathBytes || strings.ContainsRune(target, '\x00') || strings.ContainsRune(target, '\\') || hasControl(target) || strings.HasPrefix(target, "/") || windowsVolume(target) {
		return fmt.Errorf("%w: invalid target %q for %q", ErrArchiveSymlink, target, name)
	}
	return nil
}

func validateParentsAndLinks(entries map[string]archiveEntry, limits Limits) error {
	for name, entry := range entries {
		for i := strings.LastIndexByte(name, '/'); i >= 0; i = strings.LastIndexByte(name[:i], '/') {
			if p, ok := entries[name[:i]]; ok && p.kind != entryDirectory {
				return fmt.Errorf("%w: path %q has non-directory parent", ErrArchiveEntry, name)
			}
		}
		if entry.kind == entrySymlink {
			if err := resolveLink(name, entries, limits); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveLink(name string, entries map[string]archiveEntry, limits Limits) error {
	link := entries[name]
	pending := []string{}
	if base := path.Dir(name); base != "." {
		pending = append(pending, strings.Split(base, "/")...)
	}
	pending = append(pending, strings.Split(link.target, "/")...)
	resolved := []string{}
	seen := map[string]bool{}
	depth := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(resolved) == 0 {
				return fmt.Errorf("%w: symlink %q leaves root", ErrArchiveSymlink, name)
			}
			resolved = resolved[:len(resolved)-1]
			continue
		default:
			resolved = append(resolved, part)
		}
		if len(resolved) > limits.MaxPathDepth {
			return fmt.Errorf("%w: symlink %q is too deep", ErrArchiveSymlink, name)
		}
		current := strings.Join(resolved, "/")
		entry, ok := entries[current]
		if !ok {
			continue
		}
		if entry.kind == entryRegular && len(pending) > 0 {
			return fmt.Errorf("%w: symlink %q enters a file", ErrArchiveSymlink, name)
		}
		if entry.kind != entrySymlink {
			continue
		}
		depth++
		if depth > limits.MaxSymlinkDepth || seen[current] {
			return fmt.Errorf("%w: symlink %q loops or exceeds depth", ErrArchiveSymlink, name)
		}
		seen[current] = true
		resolved = resolved[:len(resolved)-1]
		pending = append(strings.Split(entry.target, "/"), pending...)
	}
	return nil
}

type boundedReader struct {
	ctx       context.Context
	r         io.Reader
	remaining int64
}

func (r *boundedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining+1] // distinguish an exact fit from truncated input
	}
	n, err := r.r.Read(p)
	if int64(n) > r.remaining {
		return 0, ErrArchiveTooLarge
	}
	r.remaining -= int64(n)
	return n, err
}

// WriteGitArchive makes the selected directory the site root. Only content and
// paths contribute to the output, not the commit ID, timestamps or file owners.
func WriteGitArchive(ctx context.Context, dst io.Writer, src io.Reader, directory string, limits Limits) error {
	prefix := ""
	if directory != "" && directory != "." {
		prefix = directory + "/"
	}
	input := &boundedReader{ctx: ctx, r: src, remaining: limits.MaxTarBytes}
	tr := tar.NewReader(input)
	gz := gzip.NewWriter(dst)
	tw := tar.NewWriter(gz)
	buf := make([]byte, 32*1024)
	var count int
	var size int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := strings.TrimSuffix(h.Name, "/")
		if h.Typeflag == tar.TypeDir && strings.HasPrefix(prefix, name+"/") {
			continue // git archive includes the ancestors of the selected directory
		}
		name, found := strings.CutPrefix(name, prefix)
		if !found || name == "" {
			return ErrArchivePath
		}
		count++
		if count > limits.MaxEntries || h.Size > limits.MaxFileBytes || size > limits.MaxSiteBytes-h.Size {
			return ErrArchiveTooLarge
		}
		size += h.Size
		header := &tar.Header{Name: name, Typeflag: h.Typeflag, Mode: 0o644, Format: tar.FormatPAX}
		switch h.Typeflag {
		case tar.TypeReg:
			header.Size = h.Size
		case tar.TypeDir:
			header.Mode = 0o755
		case tar.TypeSymlink:
			header.Linkname = h.Linkname
		default:
			return fmt.Errorf("%w: unsupported Git archive type %d at %q", ErrArchiveEntry, h.Typeflag, name)
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if header.Size > 0 {
			if _, err := io.CopyBuffer(tw, tr, buf); err != nil {
				return err
			}
		}
	}
	// Drain Git's block padding before waiting for the command to exit.
	if _, err := io.Copy(io.Discard, input); err != nil {
		return err
	}
	return errors.Join(tw.Close(), gz.Close())
}
