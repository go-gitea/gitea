// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

type RoundTripFunc func(req *http.Request) *http.Response

func (f RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

type DummyTransferAdapter struct{}

func (a *DummyTransferAdapter) Name() string {
	return "dummy"
}

func (a *DummyTransferAdapter) Download(ctx context.Context, l *Link) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("dummy")), nil
}

func (a *DummyTransferAdapter) Upload(ctx context.Context, l *Link, p Pointer, r io.Reader) error {
	return nil
}

func (a *DummyTransferAdapter) Verify(ctx context.Context, l *Link, p Pointer) error {
	return nil
}

func lfsTestRoundtripHandler(req *http.Request, pointer Pointer) *http.Response {
	object := &ObjectResponse{Pointer: pointer}
	batchResponse := BatchResponse{Transfer: "dummy", Objects: []*ObjectResponse{object}}
	switch strings.TrimSuffix(req.URL.Host, ".io") {
	case "status-not-ok":
		return &http.Response{StatusCode: http.StatusBadRequest}
	case "plaintext-error":
		return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: io.NopCloser(strings.NewReader("Not Found"))}
	case "invalid-json-response":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("invalid json"))}
	case "legacy-batch-request-download":
		object.Links = map[string]*Link{"download": {}}
	case "response-no-objects":
		batchResponse.Objects = nil
	case "unknown-transfer-adapter":
		batchResponse = BatchResponse{Transfer: "unknown_adapter"}
	case "error-in-response-objects":
		object.Error = &ObjectError{Code: http.StatusNotFound, Message: "Object not found"}
	case "empty-actions-map":
		object.Actions = map[string]*Link{}
	case "download-actions-map":
		object.Actions = map[string]*Link{"download": {}}
	case "upload-actions-map":
		object.Actions = map[string]*Link{"upload": {}}
	case "verify-actions-map":
		object.Actions = map[string]*Link{"verify": {}}
	case "unknown-actions-map":
		object.Actions = map[string]*Link{"unknown": {}}
	case "too-many-objects":
		batchResponse.Objects = []*ObjectResponse{{}, {}}
	case "oversized-response":
		object.Actions = map[string]*Link{"download": {Href: strings.Repeat("a", 2*maxBatchResponseSizePerObject)}}
	case "null-object":
		batchResponse.Objects = []*ObjectResponse{nil}
	case "unrequested-object":
		object.Oid = "a"
		object.Actions = map[string]*Link{"download": {Href: "https://lfs.io/download"}}
	case "null-download-action":
		object.Actions = map[string]*Link{"download": nil}
	case "mismatched-size":
		batchResponse.Transfer = ""
		object.Size = 999
		object.Actions = map[string]*Link{"download": {Href: "https://lfs.io/download"}}
	case "null-upload-action":
		object.Actions = map[string]*Link{"upload": nil}
	case "null-verify-action":
		batchResponse.Transfer = ""
		object.Actions = map[string]*Link{"upload": {Href: "https://lfs.io/upload"}, "verify": nil}
	default:
		return nil
	}

	payload := new(bytes.Buffer)
	json.NewEncoder(payload).Encode(batchResponse)

	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(payload)}
}

func TestHTTPClientTransfers(t *testing.T) {
	type clientCase struct {
		endpoint      string
		expectedError string
	}
	for _, operation := range []struct {
		name  string
		cases []clientCase
	}{
		{
			name: "download",
			cases: []clientCase{
				{"https://status-not-ok.io", `LFS server returned error, status: 400, body: ""`},
				{"https://plaintext-error.io", `LFS server returned error, status: 404, body: "Not Found"`},
				{"https://invalid-json-response.io", "/(invalid json|invalid character)/"},
				{"https://response-no-objects.io", ""},
				{"https://unknown-transfer-adapter.io", "TransferAdapter not found: "},
				{"https://error-in-response-objects.io", "Object not found"},
				{"https://empty-actions-map.io", "missing action 'download'"},
				{"https://download-actions-map.io", ""},
				{"https://upload-actions-map.io", "missing action 'download'"},
				{"https://verify-actions-map.io", "missing action 'download'"},
				{"https://unknown-actions-map.io", "missing action 'download'"},
				{"https://legacy-batch-request-download.io", ""},
				{"https://too-many-objects.io", "got 2 objects but only 1 were requested"},
				{"https://oversized-response.io", "exceeds the size limit"},
				{"https://null-object.io", "invalid object in batch response"},
				{"https://unrequested-object.io", "unrequested object in batch response"},
				{"https://null-download-action.io", "missing action 'download'"},
				{"https://mismatched-size.io", ""},
			},
		},
		{
			name: "upload",
			cases: []clientCase{
				{"https://status-not-ok.io", `LFS server returned error, status: 400, body: ""`},
				{"https://plaintext-error.io", `LFS server returned error, status: 404, body: "Not Found"`},
				{"https://invalid-json-response.io", "/(invalid json|invalid character)/"},
				{"https://response-no-objects.io", ""},
				{"https://unknown-transfer-adapter.io", "TransferAdapter not found: "},
				{"https://error-in-response-objects.io", "Object not found"},
				{"https://empty-actions-map.io", ""},
				{"https://download-actions-map.io", "missing action 'upload'"},
				{"https://upload-actions-map.io", ""},
				{"https://verify-actions-map.io", "missing action 'upload'"},
				{"https://unknown-actions-map.io", "missing action 'upload'"},
				{"https://null-upload-action.io", "missing action 'upload'"},
				{"https://null-verify-action.io", ""},
			},
		},
	} {
		t.Run(operation.name, func(t *testing.T) {
			p := Pointer{Oid: "fb8f7d8435968c4f82a726a92395be4d16f2f63116caf36c8ad35c60831ab041", Size: 6}

			hc := &http.Client{Transport: RoundTripFunc(func(req *http.Request) *http.Response {
				if req.URL.Host == "lfs.io" {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("dummy"))}
				}
				assert.Equal(t, "POST", req.Method)
				assert.Equal(t, MediaType, req.Header.Get("Content-type"))
				assert.Equal(t, AcceptHeader, req.Header.Get("Accept"))

				var batchRequest BatchRequest
				err := json.NewDecoder(req.Body).Decode(&batchRequest)
				assert.NoError(t, err)

				assert.Equal(t, operation.name, batchRequest.Operation)
				if operation.name == "download" {
					assert.Equal(t, &Reference{Name: "refs/heads/main"}, batchRequest.Ref)
				} else {
					assert.Nil(t, batchRequest.Ref)
				}
				assert.Len(t, batchRequest.Objects, 1)
				assert.Equal(t, p.Oid, batchRequest.Objects[0].Oid)
				assert.Equal(t, p.Size, batchRequest.Objects[0].Size)

				return lfsTestRoundtripHandler(req, p)
			})}
			defer test.MockVariableValue(&setting.LFSClient.BatchOperationConcurrency, 8)()
			for _, testCase := range operation.cases {
				t.Run(testCase.endpoint, func(t *testing.T) {
					client := &HTTPClient{
						client:   hc,
						endpoint: testCase.endpoint,
						transfers: map[string]TransferAdapter{
							"dummy": &DummyTransferAdapter{},
							"basic": &BasicTransferAdapter{hc},
						},
					}

					var err error
					if operation.name == "download" {
						err = client.Download(t.Context(), "refs/heads/main", []Pointer{p}, func(downloaded Pointer, content io.ReadCloser, objectError error) error {
							assert.Equal(t, p, downloaded)
							if objectError != nil {
								return objectError
							}
							b, err := io.ReadAll(content)
							assert.NoError(t, err)
							assert.Equal(t, []byte("dummy"), b)
							return nil
						})
					} else {
						err = client.Upload(t.Context(), []Pointer{p}, func(_uploaded Pointer, objectError error) (io.ReadCloser, error) {
							return io.NopCloser(strings.NewReader("dummy\n")), objectError
						})
					}
					if testCase.expectedError != "" {
						if strings.HasPrefix(testCase.expectedError, "/") && strings.HasSuffix(testCase.expectedError, "/") {
							assert.Regexp(t, strings.Trim(testCase.expectedError, "/"), err.Error())
						} else {
							assert.ErrorContains(t, err, testCase.expectedError)
						}
					} else {
						assert.NoError(t, err)
					}
				})
			}
		})
	}
}
