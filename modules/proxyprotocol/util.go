// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package proxyprotocol

import "io"

// localHeader is a v2 header carrying the LOCAL command: the 12-byte signature
// plus version/command, family and the two-byte address length, 16 bytes in all.
var localHeader = append(v2Prefix, '\x20', '\x00', '\x00', '\x00')

// WriteLocalHeader will write the ProxyProtocol Header for a local connection to the provided writer
func WriteLocalHeader(w io.Writer) error {
	_, err := w.Write(localHeader)
	return err
}
