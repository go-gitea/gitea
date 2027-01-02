// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package proxyprotocol

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

type testConn struct {
	net.Conn
	r *bytes.Reader
}

func (c *testConn) Read(b []byte) (int, error) {
	return c.r.Read(b)
}

func (*testConn) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 3000}
}

func (*testConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2), Port: 12345}
}

func v2Header(command, family byte, block []byte) []byte {
	length := binary.BigEndian.AppendUint16(nil, uint16(len(block)))
	return slices.Concat(v2Prefix, []byte{command, family}, length, block)
}

func TestConnRead(t *testing.T) {
	const payload = "GET / HTTP/1.1\r\n"
	tcp4 := []byte{192, 0, 2, 1, 192, 0, 2, 2, 0, 123, 0, 80}
	var raw testConn
	local, remote := raw.LocalAddr().String(), raw.RemoteAddr().String()
	for _, tc := range []struct {
		name          string
		header        []byte
		acceptUnknown bool
		local, remote string
	}{
		{"v2 LOCAL", localHeader, false, local, remote},
		{"v2 LOCAL with addresses", v2Header(0x20, 0x11, tcp4), false, local, remote},
		{"v2 LOCAL large block", v2Header(0x20, 0x00, make([]byte, 5000)), false, local, remote},
		{"v2 PROXY UNSPEC", v2Header(0x21, 0x00, tcp4), true, local, remote},
		{"v1 UNKNOWN", []byte("PROXY UNKNOWN\r\n"), true, local, remote},
		{"v2 PROXY TCP4", v2Header(0x21, 0x11, tcp4), false, "192.0.2.2:80", "192.0.2.1:123"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := NewConn(&testConn{r: bytes.NewReader(slices.Concat(tc.header, []byte(payload)))}, 0)
			conn.acceptUnknown = tc.acceptUnknown
			data, err := io.ReadAll(conn)
			require.NoError(t, err)
			if string(data) != payload {
				t.Errorf("Read returned %d bytes starting with %.16q, want %q", len(data), data, payload)
			}
			if got := conn.LocalAddr().String(); got != tc.local {
				t.Errorf("LocalAddr() = %s, want %s", got, tc.local)
			}
			if got := conn.RemoteAddr().String(); got != tc.remote {
				t.Errorf("RemoteAddr() = %s, want %s", got, tc.remote)
			}
		})
	}
}

func TestConnReadTruncatedLocal(t *testing.T) {
	header := v2Header(0x20, 0x00, make([]byte, 12))
	conn := NewConn(&testConn{r: bytes.NewReader(header[:len(header)-1])}, 0)
	n, err := conn.Read(make([]byte, 16))
	if n != 0 || err != io.EOF {
		t.Errorf("Read returned %d, %v, want 0, EOF", n, err)
	}
}
