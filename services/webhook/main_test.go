// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/setting"

	_ "gitea.dev/models"
	_ "gitea.dev/models/actions"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m, &unittest.TestOptions{
		SetUp: func() error {
			setting.Egress.Webhook.Allow = []policy.Rule{mustEgressRule(policy.RuleSpec{CIDRs: []string{"loopback"}, Ports: []string{"*"}})}
			setting.LoadQueueSettings()
			return Init()
		},
	})
}

func mustEgressRule(spec policy.RuleSpec) policy.Rule {
	rule, err := policy.NewRule(spec)
	if err != nil {
		panic(err)
	}
	return rule
}
