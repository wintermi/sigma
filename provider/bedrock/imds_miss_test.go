// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/wintermi/sigma"
)

// Off EC2 each instance metadata lookup only ends at its timeouts, about two
// seconds, so a miss is remembered rather than repeated on every request. A
// canceled request is not taken as a miss.
func TestDefaultCredentialDetectorRemembersInstanceMetadataMisses(t *testing.T) {
	clearAWSCredentialEnv(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", server.URL)
	detect := func(ctx context.Context) error {
		_, err := (DefaultCredentialDetector{}).Detect(ctx, bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
			Region:           "us-east-1",
			CredentialSource: CredentialSourceDefaultChain,
		})
		return err
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := detect(canceled); err == nil {
		t.Fatal("Detect with a canceled context returned no error")
	}
	if err := detect(context.Background()); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Detect error = %v, want credentials unavailable", err)
	}
	first := calls.Load()
	if first == 0 {
		t.Fatal("instance metadata was not queried after a canceled request")
	}
	if err := detect(context.Background()); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Detect error = %v, want credentials unavailable", err)
	}
	if got := calls.Load(); got != first {
		t.Fatalf("instance metadata requests = %d after a remembered miss, want %d", got, first)
	}
}
