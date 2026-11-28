// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package radius

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Device-code polling waits at least a second whatever interval the gateway
// reports. Before the fix a tiny interval polled in a tight loop and an
// interval of 0 failed the login as invalid.
func TestRadiusDeviceCodePollingWaitsAtLeastASecond(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		interval string
	}{
		{name: "tiny interval", interval: "0.001"},
		{name: "zero interval", interval: "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var tokenCalls int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/oauth/device" {
					_, _ = io.WriteString(w, `{"device_code":"device-code","user_code":"ABCD","verification_uri":"https://radius.example/device","expires_in":600,"interval":`+tt.interval+`}`)
					return
				}
				tokenCalls++
				if tokenCalls == 1 {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"error":"authorization_pending"}`)
					return
				}
				_, _ = io.WriteString(w, `{"access_token":"access-token","refresh_token":"refresh-token","expires_in":3600}`)
			}))
			t.Cleanup(server.Close)

			client := radiusOAuthTestClientConfig(server.URL)
			device, err := requestRadiusDeviceCode(context.Background(), server.Client(), client)
			if err != nil {
				t.Fatalf("requestRadiusDeviceCode returned error: %v", err)
			}
			var waits []time.Duration
			_, err = pollRadiusDeviceCodeWithWait(context.Background(), server.Client(), client, device,
				func() time.Time { return time.Unix(0, 0) },
				func(_ context.Context, duration time.Duration) error {
					waits = append(waits, duration)
					return nil
				},
			)
			if err != nil {
				t.Fatalf("pollRadiusDeviceCodeWithWait returned error: %v", err)
			}
			if got, want := waits, []time.Duration{time.Second, time.Second}; !equalRadiusDurations(got, want) {
				t.Fatalf("waits = %#v, want %#v", got, want)
			}
		})
	}
}
