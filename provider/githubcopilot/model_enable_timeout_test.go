// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package githubcopilot

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type blockingRoundTripper struct{}

func (blockingRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Enabling unconfigured models after login is best effort, so a stalled
// Copilot request must not hold up a login that has already succeeded.
// Before the fix it ran without a deadline, and login never returned.
func TestEnableUnconfiguredModelsStopsAtItsTimeout(t *testing.T) {
	t.Parallel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		enableUnconfiguredGitHubCopilotModels(context.Background(), "copilot-token", GitHubCopilotDeviceCodeLoginOptions{
			HTTPClient: &http.Client{Transport: blockingRoundTripper{}},
		}, 10*time.Millisecond)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("model enablement did not stop at its timeout")
	}
}
