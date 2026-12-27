// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package timeutil

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestTimeStampAsTimePtr(t *testing.T) {
	assert.Nil(t, TimeStamp(0).AsTimePtr())
	assert.Nil(t, TimeStamp(time.Time{}.Unix()).AsTimePtr())
	assert.EqualValues(t, 1565048259, TimeStamp(1565048259).AsTimePtr().Unix())
}
