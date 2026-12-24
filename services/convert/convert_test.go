// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"
	"time"

	asymkey_model "gitea.dev/models/asymkey"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
)

func TestToGPGKey_Expires(t *testing.T) {
	never := timeutil.TimeStamp(time.Time{}.Unix()) // how a key without an expiry is stored
	key := ToGPGKey(&asymkey_model.GPGKey{ExpiredUnix: never, SubsKey: []*asymkey_model.GPGKey{{ExpiredUnix: never}}})
	assert.Nil(t, key.Expires)
	assert.Nil(t, key.SubsKey[0].Expires)

	key = ToGPGKey(&asymkey_model.GPGKey{ExpiredUnix: 1565048259, SubsKey: []*asymkey_model.GPGKey{{ExpiredUnix: 1565048259}}})
	assert.EqualValues(t, 1565048259, key.Expires.Unix())
	assert.EqualValues(t, 1565048259, key.SubsKey[0].Expires.Unix())
}
