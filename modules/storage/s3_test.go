// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package storage

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func prepareS3StorageConfig(t *testing.T, basePath string) *setting.Storage {
	return &setting.Storage{
		S3Config: setting.S3StorageConfig{
			Endpoint:        test.ExternalServiceHTTP(t, "TEST_S3_ENDPOINT", "s3:9000"),
			AccessKeyID:     "123456",
			SecretAccessKey: "12345678",
			Bucket:          "gitea",
			Location:        "us-east-1",
			BasePath:        basePath,
		},
	}
}

func TestS3Storage(t *testing.T) {
	for _, basePath := range []string{"", "test-base-path"} {
		objStore, err := NewStorage(setting.S3StorageType, prepareS3StorageConfig(t, basePath))
		require.NoError(t, err)
		testStorageGeneral(t, objStore)
	}
}

func TestS3StorageBadRequest(t *testing.T) {
	cfg := prepareS3StorageConfig(t, "")
	cfg.S3Config.SecretAccessKey = "invalid-secret"
	_, err := NewStorage(setting.S3StorageType, cfg)
	assert.ErrorContains(t, err, "ObjectStorage.BucketExists: endpoint="+cfg.S3Config.Endpoint)
}

func TestS3Credentials(t *testing.T) {
	const (
		ExpectedAccessKey       = "ExampleAccessKeyID"
		ExpectedSecretAccessKey = "ExampleSecretAccessKeyID"
		// Use a FakeEndpoint for IAM credentials to avoid logging any
		// potential real IAM credentials when running in EC2.
		FakeEndpoint = "http://localhost"
	)

	checkCredentials := func(t *testing.T, cfg setting.S3StorageConfig, suffix string) {
		creds := buildS3Credentials(cfg)
		v, err := creds.Get()

		assert.NoError(t, err)
		assert.Equal(t, ExpectedAccessKey+suffix, v.AccessKeyID)
		assert.Equal(t, ExpectedSecretAccessKey+suffix, v.SecretAccessKey)
	}

	t.Run("Static Credentials", func(t *testing.T) {
		checkCredentials(t, setting.S3StorageConfig{
			AccessKeyID:     ExpectedAccessKey,
			SecretAccessKey: ExpectedSecretAccessKey,
			IamEndpoint:     FakeEndpoint,
		}, "")
	})

	t.Run("Chain", func(t *testing.T) {
		cfg := setting.S3StorageConfig{
			IamEndpoint: FakeEndpoint,
		}

		t.Run("EnvMinio", func(t *testing.T) {
			t.Setenv("MINIO_ACCESS_KEY", ExpectedAccessKey+"Minio")
			t.Setenv("MINIO_SECRET_KEY", ExpectedSecretAccessKey+"Minio")

			checkCredentials(t, cfg, "Minio")
		})

		t.Run("EnvAWS", func(t *testing.T) {
			t.Setenv("AWS_ACCESS_KEY", ExpectedAccessKey+"AWS")
			t.Setenv("AWS_SECRET_KEY", ExpectedSecretAccessKey+"AWS")

			checkCredentials(t, cfg, "AWS")
		})

		t.Run("FileMinio", func(t *testing.T) {
			// prevent loading any actual credentials files from the user
			t.Setenv("MINIO_SHARED_CREDENTIALS_FILE", "testdata/s3.json")
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "testdata/fake")

			checkCredentials(t, cfg, "MinioFile")
		})

		t.Run("FileAWS", func(t *testing.T) {
			// prevent loading any actual credentials files from the user
			t.Setenv("MINIO_SHARED_CREDENTIALS_FILE", "testdata/fake.json")
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "testdata/aws_credentials")

			checkCredentials(t, cfg, "AWSFile")
		})

		t.Run("IAM", func(t *testing.T) {
			// prevent loading any actual credentials files from the user
			t.Setenv("MINIO_SHARED_CREDENTIALS_FILE", "testdata/fake.json")
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", "testdata/fake")

			// Spawn a server to emulate the EC2 Instance Metadata
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// The client will actually make 3 requests here,
				// first will be to get the IMDSv2 token, second to
				// get the role, and third for the actual
				// credentials. However, we can return credentials
				// every request since we're not emulating a full
				// IMDSv2 flow.
				w.Write([]byte(`{"Code":"Success","AccessKeyId":"ExampleAccessKeyIDIAM","SecretAccessKey":"ExampleSecretAccessKeyIDIAM"}`))
			}))
			defer server.Close()

			// Use the provided EC2 Instance Metadata server
			checkCredentials(t, setting.S3StorageConfig{
				IamEndpoint: server.URL,
			}, "IAM")
		})
	})
}

func TestS3IterateObjectsPreservesListingError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<Error><Code>AccessDenied</Code><Message>injected listing failure</Message></Error>`))
	}))
	defer server.Close()
	st, err := NewStorage(setting.S3StorageType, &setting.Storage{S3Config: setting.S3StorageConfig{Endpoint: strings.TrimPrefix(server.URL, "http://"), Bucket: "gitea", Location: "us-east-1", BucketLookUpType: "path", AccessKeyID: "test-fixture", SecretAccessKey: "test-fixture"}})
	require.NoError(t, err)
	calls := 0
	err = st.IterateObjects("candidate", func(_ string, _ Object) error { calls++; return nil })
	require.ErrorIs(t, err, fs.ErrPermission)
	require.Zero(t, calls)
}
