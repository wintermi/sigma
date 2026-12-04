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

// Off EC2 each instance metadata lookup only ends at its timeouts or a refused
// connection, so a service that does not answer twice in a row is remembered
// rather than queried on every request. One unanswered lookup is not enough,
// as a slow service on EC2 also times out. A canceled request is not taken as
// a miss.
func TestDefaultCredentialDetectorRemembersInstanceMetadataMisses(t *testing.T) {
	clearAWSCredentialEnv(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Drop the connection without a response, as an absent service does.
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = conn.Close()
		}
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
	second := calls.Load()
	if second <= first {
		t.Fatalf("instance metadata requests = %d after one unanswered lookup, want more than %d", second, first)
	}
	if err := detect(context.Background()); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Detect error = %v, want credentials unavailable", err)
	}
	if got := calls.Load(); got != second {
		t.Fatalf("instance metadata requests = %d after two unanswered lookups, want %d", got, second)
	}
}

// An HTTP error, such as IMDS throttling, comes from a metadata service that
// is present, so the next request asks it again instead of failing for the
// whole miss window.
func TestDefaultCredentialDetectorRetriesInstanceMetadataAfterHTTPError(t *testing.T) {
	clearAWSCredentialEnv(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", server.URL)
	detect := func() error {
		_, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
			Region:           "us-east-1",
			CredentialSource: CredentialSourceDefaultChain,
		})
		return err
	}

	if err := detect(); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Detect error = %v, want credentials unavailable", err)
	}
	first := calls.Load()
	if err := detect(); !errors.Is(err, sigma.ErrCredentialUnavailable) {
		t.Fatalf("Detect error = %v, want credentials unavailable", err)
	}
	if got := calls.Load(); got <= first {
		t.Fatalf("instance metadata requests = %d after a throttled lookup, want more than %d", got, first)
	}
}
