// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfstransfer

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"

	"gitea.dev/modules/lfstransfer/backend"

	"github.com/charmbracelet/git-lfs-transfer/transfer"
)

func Main(ctx context.Context, ownerName, repoName, verb, token string) error {
	logger := newLogger()
	backendReqPath := fmt.Sprintf("api/internal/repo/%s/%s.git/info/lfs", url.PathEscape(ownerName), url.PathEscape(repoName))
	giteaBackend, err := backend.New(ctx, backendReqPath, verb, token, logger)
	if err != nil {
		return err
	}

	pktLine, p := newProcessor(os.Stdin, os.Stdout, giteaBackend, logger)
	for _, cap := range backend.Capabilities {
		if err := pktLine.WritePacketText(cap); err != nil {
			logger.Log("error sending capability due to error:", err)
		}
	}
	if err := pktLine.WriteFlush(); err != nil {
		logger.Log("error flushing capabilities:", err)
	}
	defer logger.Log("done processing commands")
	switch verb {
	case "upload":
		return p.ProcessCommands(transfer.UploadOperation)
	case "download":
		return p.ProcessCommands(transfer.DownloadOperation)
	default:
		return fmt.Errorf("unknown operation %q", verb)
	}
}

func newProcessor(r io.Reader, w io.Writer, b transfer.Backend, logger transfer.Logger) (*transfer.Pktline, *transfer.Processor) {
	limiter := &commandLimiter{Backend: b, r: r, w: w}
	pktLine := transfer.NewPktline(limiter, limiter, logger)
	return pktLine, transfer.NewProcessor(pktLine, limiter, logger)
}
