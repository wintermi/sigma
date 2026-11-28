// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"context"
	"testing"

	"github.com/wintermi/sigma"
)

// An application inference profile ARN names no model family, so the request
// format must follow the model the profile serves. Before the fix the format
// was chosen from the ARN: Cohere models got Titan's payload, and Titan v2
// silently dropped the requested dimensions.
func TestBedrockEmbeddingsThroughInferenceProfileUseTheModelFormat(t *testing.T) {
	t.Parallel()

	const arn = "arn:aws:bedrock:us-east-1:123456789012:application-inference-profile/a1b2c3d4"
	tests := []struct {
		name     string
		model    sigma.ModelID
		request  sigma.EmbeddingRequest
		response string
		check    func(t *testing.T, payload map[string]any)
	}{
		{
			name:     "cohere batch",
			model:    "cohere.embed-english-v3",
			request:  sigma.EmbeddingRequest{Inputs: []string{"alpha", "beta"}},
			response: `{"embeddings":{"float":[[0.1],[0.2]]}}`,
			check: func(t *testing.T, payload map[string]any) {
				if texts, _ := payload["texts"].([]any); len(texts) != 2 {
					t.Fatalf("payload = %#v, want Cohere texts", payload)
				}
			},
		},
		{
			name:     "titan v2 dimensions",
			model:    "amazon.titan-embed-text-v2:0",
			request:  sigma.EmbeddingRequest{Inputs: []string{"alpha"}, Dimensions: 2},
			response: `{"embedding":[0.1,0.2],"inputTextTokenCount":1}`,
			check: func(t *testing.T, payload map[string]any) {
				if got, want := payload["dimensions"], float64(2); got != want {
					t.Fatalf("dimensions = %v, want %v", got, want)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			requests := make(chan capturedEmbeddingRequest, 1)
			server := bedrockEmbeddingServer(t, requests, tt.response)
			defer server.Close()

			model := bedrockEmbeddingModel(tt.model)
			client := bedrockEmbeddingTestClient(t, model, server.URL)
			if _, err := client.Embed(context.Background(), model, tt.request,
				sigma.WithEmbeddingProviderOption(sigma.ProviderAmazonBedrock, providerOptionInferenceProfileARN, arn),
			); err != nil {
				t.Fatalf("Embed returned error: %v", err)
			}

			request := receiveEmbeddingRequest(t, requests)
			if got, want := request.Path, "/model/"+arn+"/invoke"; got != want {
				t.Fatalf("path = %q, want the profile ARN in %q", got, want)
			}
			tt.check(t, decodeEmbeddingPayload(t, request.Body))
		})
	}
}
