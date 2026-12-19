// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
)

var ErrDomainBusy = errors.New("another Pages domain change is still pending")

// AddDomain reserves one custom Host and returns its business TXT value.
func AddDomain(ctx context.Context, repoID int64, rawHost string) (*pages_model.Domain, error) {
	host, err := normalizeDomainName(rawHost)
	created := &pages_model.Domain{RepoID: repoID, Host: host, TXTResult: pages_model.TXTResultPending}
	if err != nil || len(created.TXTName()) > 253 {
		return nil, ErrInvalidAddress
	}
	created.TXTToken = generateToken()
	err = withDomainLock(ctx, func(ctx context.Context) error {
		return withStateChange(ctx, func(ctx context.Context, updated int64) error {
			site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
			if err != nil {
				return err
			}
			if !has || site.Deleted {
				return util.ErrNotExist
			}
			if existing, has, err := pages_model.GetDomainByHost(ctx, host); err != nil {
				return err
			} else if has {
				if existing.RepoID == repoID && existing.State != pages_model.DomainStateReleasing {
					created = existing
					return nil
				}
				return ErrDomainConflict
			}
			if err := checkDomainConflict(ctx, host, nil); err != nil {
				return err
			}
			domains, err := pages_model.ListDomainsByRepoID(ctx, repoID)
			if err != nil {
				return err
			}
			for _, existing := range domains {
				if existing.State == pages_model.DomainStatePending || existing.State == pages_model.DomainStateReleasing {
					return ErrDomainBusy
				}
			}
			state := pages_model.DomainStatePending
			if !setting.Pages.RequireGiteaTXTRecord {
				state = pages_model.DomainStateActive
				if err := pages_model.MarkActiveDomainsReleasing(ctx, repoID); err != nil {
					return err
				}
			}
			created.State, created.CreatedUnixNano = state, updated
			if err := pages_model.InsertDomain(ctx, created); err != nil {
				return err
			}
			if state == pages_model.DomainStateActive {
				site.PagesUpdatedUnixNano = updated
				return pages_model.UpdateSite(ctx, site)
			}
			return nil
		})
	})
	if err != nil {
		return nil, fmt.Errorf("AddDomain: %w", err)
	}
	if created.State == pages_model.DomainStateActive {
		if err := ReleaseConfirmedDomains(ctx, repoID); err != nil {
			return nil, fmt.Errorf("AddDomain: release replaced domain: %w", err)
		}
	}
	return created, nil
}

// RemoveDomain starts releasing an active binding or cancels an unverified one.
func RemoveDomain(ctx context.Context, repoID, domainID int64) error {
	err := withDomainLock(ctx, func(ctx context.Context) error {
		return withStateChange(ctx, func(ctx context.Context, updated int64) error {
			domain, has, err := pages_model.GetDomainByID(ctx, domainID)
			if err != nil {
				return err
			}
			if !has || domain.RepoID != repoID {
				return util.ErrNotExist
			}
			if domain.State == pages_model.DomainStatePending {
				return pages_model.DeleteDomainByID(ctx, domainID)
			}
			if domain.State == pages_model.DomainStateReleasing {
				return nil
			}
			domain.State = pages_model.DomainStateReleasing
			if err := pages_model.UpdateDomain(ctx, domain); err != nil {
				return err
			}
			site, has, err := pages_model.GetSiteByRepoID(ctx, repoID)
			if err != nil {
				return err
			}
			if has {
				site.PagesUpdatedUnixNano = updated
				return pages_model.UpdateSite(ctx, site)
			}
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("RemoveDomain: %w", err)
	}
	return ReleaseConfirmedDomains(ctx, repoID)
}

// VerifyDueDomains verifies a bounded batch using the configured TXT requirement.
func VerifyDueDomains(ctx context.Context, limit int) error {
	if limit <= 0 || limit > 500 {
		return errors.New("VerifyDueDomains: invalid batch size")
	}
	domains, err := listDomainsDueForVerification(ctx, limit)
	if err != nil {
		return fmt.Errorf("VerifyDueDomains: query: %w", err)
	}
	resolver := pagesTXTResolver()
	var allErrors error
	for _, domain := range domains {
		if err := verifyDomain(ctx, domain, resolver.LookupTXT); err != nil {
			log.Warn("Pages TXT check for domain %d: %v", domain.ID, err)
			allErrors = errors.Join(allErrors, fmt.Errorf("VerifyDueDomains: domain %d: %w", domain.ID, err))
		}
	}
	return allErrors
}

func listDomainsDueForVerification(ctx context.Context, limit int) ([]*pages_model.Domain, error) {
	domains := make([]*pages_model.Domain, 0, limit)
	query := db.GetEngine(ctx)
	if setting.Pages.RequireGiteaTXTRecord {
		cutoff := timeutil.TimeStampNow().AddDuration(-setting.Pages.DomainVerificationInterval)
		query = query.Where("state != ? AND txt_last_check_unix <= ?", pages_model.DomainStateReleasing, cutoff).Asc("txt_last_check_unix", "id")
	} else {
		query = query.Where("state = ?", pages_model.DomainStatePending).Asc("id")
	}
	if err := query.Limit(limit).Find(&domains); err != nil {
		return nil, err
	}
	return domains, nil
}

func pagesTXTResolver() *net.Resolver {
	if setting.Pages.DNSResolver != "" {
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		return &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, setting.Pages.DNSResolver)
			},
		}
	}
	return net.DefaultResolver
}

func verifyDomain(ctx context.Context, domain *pages_model.Domain, lookupTXT func(context.Context, string) ([]string, error)) error {
	requireTXT := setting.Pages.RequireGiteaTXTRecord
	var result pages_model.TXTResult
	if requireTXT {
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		records, err := lookupTXT(lookupCtx, domain.TXTName())
		cancel()
		dnsErr, _ := errors.AsType[*net.DNSError](err)
		switch {
		case err != nil && (dnsErr == nil || !dnsErr.IsNotFound):
			result = pages_model.TXTResultTemporaryError
		case slices.Contains(records, domain.TXTToken):
			result = pages_model.TXTResultValid
		default:
			result = pages_model.TXTResultInvalid
		}
	}

	activated := false
	err := withDomainLock(ctx, func(ctx context.Context) error {
		return withStateChange(ctx, func(ctx context.Context, updated int64) error {
			// The binding may have been removed while the DNS lookup was in progress.
			current, has, err := pages_model.GetDomainByID(ctx, domain.ID)
			if err != nil || !has || current.State == pages_model.DomainStateReleasing {
				return err
			}
			site, has, err := pages_model.GetSiteByRepoID(ctx, current.RepoID)
			if err != nil || !has || site.Deleted {
				return err
			}
			previous := current.TXTResult
			if requireTXT {
				current.TXTLastCheckUnix = timeutil.TimeStampNow()
				current.TXTResult = result
				if result == pages_model.TXTResultValid {
					current.TXTLastSuccessUnixNano = timeutil.TimeStampNano(updated)
				}
			}
			if current.State == pages_model.DomainStatePending {
				if !requireTXT || result == pages_model.TXTResultValid {
					if err := pages_model.MarkActiveDomainsReleasing(ctx, current.RepoID); err != nil {
						return err
					}
					current.State = pages_model.DomainStateActive
					activated = true
				} else if updated-current.CreatedUnixNano >= int64(24*time.Hour) {
					return pages_model.DeleteDomainByID(ctx, current.ID)
				}
			}
			if err := pages_model.UpdateDomain(ctx, current); err != nil {
				return err
			}
			// On failure Pages evaluates the grace period from the last successful check.
			if activated || current.State == pages_model.DomainStateActive && previous != current.TXTResult {
				site.PagesUpdatedUnixNano = updated
				return pages_model.UpdateSite(ctx, site)
			}
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("verifyDomain: %w", err)
	}
	if activated {
		return ReleaseConfirmedDomains(ctx, domain.RepoID)
	}
	return nil
}
