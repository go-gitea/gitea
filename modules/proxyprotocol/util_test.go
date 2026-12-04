// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package proxyprotocol

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteLocalHeader(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, WriteLocalHeader(&buf))
	assert.Len(t, buf.Bytes(), 16)
	assert.Equal(t, append([]byte(nil), append(v2Prefix, '\x20', '\x00', '\x00', '\x00')...), buf.Bytes())

	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	payload := []byte("GET / HTTP/1.1\r\n")
	errCh := make(chan error, 1)
	go func() {
		if err := WriteLocalHeader(clientConn); err != nil {
			errCh <- err
			return
		}
		_, err := clientConn.Write(payload)
		errCh <- err
	}()

	pConn := NewConn(serverConn, time.Second)
	got := make([]byte, len(payload))
	_, err := io.ReadFull(pConn, got)
	require.NoError(t, err)
	require.NoError(t, <-errCh)
	assert.Equal(t, payload, got)
}
