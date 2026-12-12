// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/setting"
)

type DeploymentStatus string

const (
	DeploymentStatusPublishing DeploymentStatus = "running"
	DeploymentStatusPublished  DeploymentStatus = "success"
	DeploymentStatusFailed     DeploymentStatus = "failure"
	DeploymentStatusDisabled   DeploymentStatus = "cancelled"
)

// DeploymentTarget groups the instances serving one public URL.
type DeploymentTarget struct {
	URL            string
	Custom         bool
	Status         DeploymentStatus
	PublishedCount int
	Instances      []InstanceStatus
}

type InstanceStatus struct {
	ID        int64
	Status    DeploymentStatus
	ErrorCode pages_model.InstanceErrorCode
}

func resolveInstanceStatus(instance *pages_model.InstanceDeployment, digest string, custom bool) InstanceStatus {
	status := InstanceStatus{ID: instance.ID, Status: DeploymentStatusPublishing}
	result := &instance.Result
	published := result.DefaultPublished
	if custom {
		if result.AppliedRequireGiteaTXTRecord != setting.Pages.RequireGiteaTXTRecord {
			return status
		}
		published = result.CustomPublished
	}
	if result.ConfigApplied && result.ActualTarGzSHA256 == digest && published {
		status.Status = DeploymentStatusPublished
	} else if result.ErrorCode != "" {
		status.Status, status.ErrorCode = DeploymentStatusFailed, result.ErrorCode
	}
	return status
}

func (s DeploymentStatus) merge(next DeploymentStatus) DeploymentStatus {
	switch {
	case s == DeploymentStatusFailed || next == DeploymentStatusFailed:
		return DeploymentStatusFailed
	case s == DeploymentStatusPublishing || next == DeploymentStatusPublishing:
		return DeploymentStatusPublishing
	default:
		return next
	}
}

// GetDeploymentTargets lists default URLs first, then custom URLs, in first-instance order.
func GetDeploymentTargets(ctx context.Context, repo *repo_model.Repository, site *pages_model.Site, digest string) ([]*DeploymentTarget, error) {
	instances, err := pages_model.ListInstanceDeployments(ctx, site)
	if err != nil || len(instances) == 0 {
		return nil, err
	}
	var customHost string
	if _, err := db.GetEngine(ctx).Table(new(pages_model.Domain)).Cols("host").
		Where("repo_id = ? AND state = ?", site.RepoID, pages_model.DomainStateActive).Get(&customHost); err != nil {
		return nil, err
	}

	var defaults, customs []*DeploymentTarget
	byURL := make(map[string]*DeploymentTarget)
	add := func(instance *pages_model.InstanceDeployment, address string, custom bool) {
		key := address
		if key == "" {
			key = instance.RootURL
		}
		target := byURL[key]
		if target == nil {
			target = &DeploymentTarget{URL: address, Custom: custom}
			byURL[key] = target
			if custom {
				customs = append(customs, target)
			} else {
				defaults = append(defaults, target)
			}
		}
		status := InstanceStatus{ID: instance.ID, Status: DeploymentStatusDisabled}
		if site.Enabled {
			status = resolveInstanceStatus(instance, digest, custom)
			if address == "" {
				status.Status, status.ErrorCode = DeploymentStatusFailed, ""
			}
		}
		target.Instances = append(target.Instances, status)
		target.Status = target.Status.merge(status.Status)
		if status.Status == DeploymentStatusPublished {
			target.PublishedCount++
		}
	}
	for _, instance := range instances {
		// An invalid owner subdomain affects only this default address.
		address, _ := DefaultSiteURL(instance.RootURL, repo.OwnerName, repo.LowerName)
		add(instance, address, false)
		if customHost != "" {
			scheme, _, _ := strings.Cut(instance.RootURL, "://")
			add(instance, scheme+"://"+customHost+"/", true)
		}
	}
	return append(defaults, customs...), nil
}
