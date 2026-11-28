// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"errors"
	"testing"

	"github.com/wintermi/sigma"
)

// Bedrock sends mid-stream exceptions as a JSON payload with a message field.
// Before the fix the whole payload became the error message, so callers saw
// {"message":"..."} instead of the message.
func TestStreamExceptionUsesThePayloadMessage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		payload string
		want    string
	}{
		{name: "json payload", payload: `{"message":"Input is too long for requested model."}`, want: "Input is too long for requested model."},
		{name: "text payload", payload: "service unavailable", want: "service unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			event, ok := converseEventFromFrame(&eventStreamFrame{MessageType: "exception", ExceptionType: "validationException", Payload: []byte(tt.payload)})
			if !ok || event.Kind != ConverseEventError {
				t.Fatalf("event = %+v, want an error event", event)
			}
			var providerErr *sigma.ProviderError
			if !errors.As(event.Err, &providerErr) {
				t.Fatalf("error = %T, want *sigma.ProviderError", event.Err)
			}
			if got := providerErr.ProviderMessage; got != tt.want {
				t.Fatalf("provider message = %q, want %q", got, tt.want)
			}
		})
	}
}
