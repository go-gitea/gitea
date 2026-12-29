// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCreatePointerResultsFromCatFileBatchCanceled(t *testing.T) {
	pointer := Pointer{Oid: "4d7a214614ab2935c943f9e0ff69d22eadbb8f32b1258daaa5e2ca24d17e2393", Size: 12345}.StringContent()
	catFileBatch := fmt.Sprintf("%s blob %d\n%s\n", strings.Repeat("a", 40), len(pointer), pointer)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	unread := make(chan PointerBlob) // a caller that returned early no longer reads the pointers
	err := createPointerResultsFromCatFileBatch(ctx, io.NopCloser(strings.NewReader(catFileBatch)), unread)
	assert.ErrorIs(t, err, context.Canceled)
}
