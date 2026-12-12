// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"math/big"
	"net/netip"
	"net/url"
	"strings"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/setting"

	"golang.org/x/net/idna"
	"xorm.io/builder"
)

const ownerAlphabet = "-._0123456789abcdefghijklmnopqrstuvwxyz"

var domainNameProfile = idna.New(
	idna.MapForLookup(),
	idna.BidiRule(),
	idna.VerifyDNSLength(true),
)

// DefaultSiteURL derives the public address from the instance root and the
// current repository names. The repository ID remains the internal identity.
func DefaultSiteURL(rootURL, ownerName, repoName string) (string, error) {
	root, err := url.Parse(rootURL)
	if err != nil || root.Host == "" || root.Scheme == "" || ownerName == "" || repoName == "" {
		return "", ErrInvalidAddress
	}
	label, err := encodeOwnerDNSLabel(strings.ToLower(ownerName))
	if err != nil {
		return "", err
	}
	host := label + "." + strings.ToLower(root.Hostname())
	if len(host) > 253 || root.Port() != "" {
		return "", ErrInvalidAddress
	}
	base := root.Scheme + "://" + host + "/"
	if strings.EqualFold(repoName, ".pages") {
		return base, nil
	}
	return base + url.PathEscape(strings.ToLower(repoName)) + "/", nil
}

// FirstDefaultSiteURL returns the first valid default address in instance ID order.
func FirstDefaultSiteURL(ctx context.Context, repo *repo_model.Repository) string {
	instances, err := pages_model.ListInstances(ctx)
	if err != nil {
		return ""
	}
	for _, instance := range instances {
		if instance.RootURL == "" {
			continue
		}
		address, err := DefaultSiteURL(instance.RootURL, repo.OwnerName, repo.LowerName)
		if err == nil {
			return address
		}
	}
	return ""
}

func encodeOwnerDNSLabel(owner string) (string, error) {
	if owner == "" || len(owner) > 40 {
		return "", ErrInvalidAddress
	}
	direct := !strings.HasPrefix(owner, "x-") && owner[0] != '-' && owner[len(owner)-1] != '-'
	for i := 0; i < len(owner); i++ {
		c := owner[i]
		if strings.IndexByte(ownerAlphabet, c) < 0 {
			return "", ErrInvalidAddress
		}
		if c == '.' || c == '_' {
			direct = false
		}
	}
	if direct {
		return owner, nil
	}
	number := new(big.Int)
	base := big.NewInt(int64(len(ownerAlphabet) + 1))
	for i := 0; i < len(owner); i++ {
		number.Mul(number, base)
		number.Add(number, big.NewInt(int64(strings.IndexByte(ownerAlphabet, owner[i])+1)))
	}
	return "x-" + number.Text(36), nil
}

func normalizeDomainName(raw string) (string, error) {
	host, err := domainNameProfile.ToASCII(raw)
	if err != nil || !strings.Contains(host, ".") {
		return "", ErrInvalidAddress
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", ErrInvalidAddress
	}
	return host, nil
}

func normalizeRootURL(raw string) (string, string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.Port() != "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return "", "", ErrInvalidAddress
	}
	host, err := normalizeDomainName(u.Hostname())
	if err != nil || u.Host != u.Hostname() {
		return "", "", ErrInvalidAddress
	}
	if len("_acme-challenge."+host) > 253 {
		return "", "", ErrInvalidAddress
	}
	return u.Scheme + "://" + host, host, nil
}

func dnsNamespacesOverlap(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

func checkDomainConflict(ctx context.Context, host string, registering *pages_model.Instance) error {
	if dnsNamespacesOverlap(host, setting.AppDomain) {
		return ErrDomainConflict
	}
	instances, err := pages_model.ListInstances(ctx)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if instance.RootURL == "" {
			continue
		}
		if registering != nil && (instance.ID == registering.ID || instance.RootURL == registering.RootURL) {
			continue
		}
		root, err := url.Parse(instance.RootURL)
		if err != nil {
			return err
		}
		if dnsNamespacesOverlap(host, root.Hostname()) {
			return ErrDomainConflict
		}
	}
	if registering == nil {
		return nil
	}
	parents := []string{host}
	for i, c := range host {
		if c == '.' {
			parents = append(parents, host[i+1:])
		}
	}
	overlap := builder.Or(builder.In("host", parents), builder.Like{"host", "%." + host})
	if exists, err := db.GetEngine(ctx).Where(overlap).Exist(new(pages_model.Domain)); err != nil {
		return err
	} else if exists {
		return ErrDomainConflict
	}
	return nil
}
