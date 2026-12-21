// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package queue

import (
	"context"
	"time"

	"gitea.dev/modules/log"
)

var pushBlockTime = 5 * time.Second

type baseQueue interface {
	PushItem(ctx context.Context, data []byte) error
	PopItem(ctx context.Context) ([]byte, error)
	HasItem(ctx context.Context, data []byte) (bool, error)
	Len(ctx context.Context) (int, error)
	Close() error
	RemoveAll(ctx context.Context) error
}

func popItemByChan(ctx context.Context, queueName string, popItemFn func(ctx context.Context) ([]byte, error)) chan []byte {
	chanItem := make(chan []byte)
	go func() {
		defer close(chanItem)
		for {
			it, err := popItemFn(ctx)
			if err != nil && ctx.Err() == nil {
				log.Error("Failed to pop item from queue %q, it stops running: %v", queueName, err)
			}
			if err != nil || it == nil {
				return
			}
			chanItem <- it
		}
	}()
	return chanItem
}

type baseQueueNotifiableInterface interface {
	getNotifySignalChan() chan struct{}
}

type baseQueueNotifiable struct {
	notifySignal chan struct{}
}

var _ baseQueueNotifiableInterface = (*baseQueueNotifiable)(nil)

func (n *baseQueueNotifiable) notifyPushItem() {
	select {
	case n.notifySignal <- struct{}{}:
	default:
	}
}

func (n *baseQueueNotifiable) getNotifySignalChan() chan struct{} {
	return n.notifySignal
}

func newBaseQueueNotifiable() *baseQueueNotifiable {
	return &baseQueueNotifiable{notifySignal: make(chan struct{}, 1)}
}
