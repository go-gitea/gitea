// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCalculateTrustStatus(t *testing.T) {
	signer := &user_model.User{ID: 2}
	newVerification := func(sshKey bool) *CommitVerification {
		v := &CommitVerification{Verified: true, SigningUser: signer, CommittingUser: signer}
		if sshKey {
			v.SigningSSHKey = &PublicKey{}
		} else {
			v.SigningKey = &GPGKey{KeyID: "ABCDEF"}
		}
		return v
	}

	for _, sshKey := range []bool{false, true} {
		for _, isMember := range []bool{false, true} {
			expected := "untrusted"
			if isMember {
				expected = "trusted"
			}
			for _, trustModel := range []repo_model.TrustModelType{repo_model.CollaboratorTrustModel, repo_model.CollaboratorCommitterTrustModel} {
				calls := 0
				isOwnerMemberCollaborator := func(*user_model.User) (bool, error) {
					calls++
					return isMember, nil
				}
				check := func(cache map[int64]bool, expectedCalls int) {
					v := newVerification(sshKey)
					require.NoError(t, CalculateTrustStatus(v, trustModel, isOwnerMemberCollaborator, cache))
					assert.Equal(t, expected, v.TrustStatus, "ssh=%v member=%v model=%v nil cache=%v", sshKey, isMember, trustModel, cache == nil)
					assert.Equal(t, expectedCalls, calls, "ssh=%v member=%v model=%v nil cache=%v", sshKey, isMember, trustModel, cache == nil)
				}
				memberCache := map[int64]bool{}
				check(memberCache, 1)
				check(memberCache, 1) // served from the cache
				check(nil, 2)
			}
		}
	}
}
