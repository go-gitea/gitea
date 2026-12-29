// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package templates

import (
	"testing"

	"gitea.dev/models/avatars"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
)

func TestAvatarHTML(t *testing.T) {
	assert.Equal(t, `<img loading="lazy" alt class="avatar" src="/a.png" title="A &amp; B" width="20" height="20">`, string(AvatarHTML("/a.png", 20, "avatar", "A & B")))
	assert.Equal(t, `<img loading="lazy" alt class="avatar" src="/a.png" width="20" height="20">`, string(AvatarHTML("/a.png", 20, "avatar", "")))
}

func TestAvatarNil(t *testing.T) {
	au := NewAvatarUtils(t.Context())
	want := AvatarHTML(avatars.DefaultAvatarLink(), 24, avatars.DefaultAvatarClass, "")
	for _, item := range []any{nil, (*user_model.User)(nil), (*repo_model.Collaborator)(nil), (*organization.Organization)(nil)} {
		assert.Equal(t, want, au.Avatar(item, 24), "%T", item)
	}
}
