// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package proxyprotocol

import (
	"bytes"
	"io"
	"net"
	"testing"
)

func TestWriteLocalHeaderWritesV2Header(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteLocalHeader(&buf); err != nil {
		t.Fatalf("WriteLocalHeader: %v", err)
	}
	if got := buf.Len(); got != 16 {
		t.Fatalf("local header is %d bytes, want 16", got)
	}
	want := []byte("\x0D\x0A\x0D\x0A\x00\x0D\x0A\x51\x55\x49\x54\x0A\x20\x00\x00\x00")
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("local header = %q, want %q", buf.Bytes(), want)
	}
}

func TestLocalHeaderLeavesFollowingDataAligned(t *testing.T) {
	server, client := net.Pipe()
	go func() {
		_ = WriteLocalHeader(server)
		_, _ = server.Write([]byte("PING"))
		_ = server.Close()
	}()
	conn := NewConn(client, 0)
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read after local header: %v", err)
	}
	if string(got) != "PING" {
		t.Fatalf("read %q after local header, want %q", got, "PING")
	}
}
