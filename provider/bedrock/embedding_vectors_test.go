// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"reflect"
	"testing"

	"github.com/wintermi/sigma"
)

func TestBedrockEmbeddingDecodersWireVectorValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		decode     func([]byte) (sigma.Embeddings, error)
		body       string
		wantVector []float32
	}{
		{
			name: "cohere flat valid",
			decode: func(body []byte) (sigma.Embeddings, error) {
				return decodeCohereEmbeddingResponse(sigma.EmbeddingModel{}, 1, body)
			},
			body:       `{"embeddings":[[0,0]]}`,
			wantVector: []float32{0, 0},
		},
		{
			name: "titan malformed",
			decode: func(body []byte) (sigma.Embeddings, error) {
				return decodeTitanEmbeddingResponse(sigma.EmbeddingModel{}, body)
			},
			body: `{"embedding":[null]}`,
		},
		{
			name: "nova malformed",
			decode: func(body []byte) (sigma.Embeddings, error) {
				return decodeNovaEmbeddingResponse(sigma.EmbeddingModel{}, body)
			},
			body: `{"embeddings":[{"embedding":[null]}]}`,
		},
		{
			name: "cohere flat malformed",
			decode: func(body []byte) (sigma.Embeddings, error) {
				return decodeCohereEmbeddingResponse(sigma.EmbeddingModel{}, 1, body)
			},
			body: `{"embeddings":[[null]]}`,
		},
		{
			name: "cohere float malformed",
			decode: func(body []byte) (sigma.Embeddings, error) {
				return decodeCohereEmbeddingResponse(sigma.EmbeddingModel{}, 1, body)
			},
			body: `{"embeddings":{"float":[[null]]}}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result, err := tt.decode([]byte(tt.body))
			if tt.wantVector != nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if len(result.Vectors) != 1 || !reflect.DeepEqual(result.Vectors[0].Vector, tt.wantVector) {
					t.Fatalf("vectors = %#v, want [%v]", result.Vectors, tt.wantVector)
				}
				return
			}
			if err == nil || len(result.Vectors) != 0 {
				t.Fatalf("malformed vector accepted: %#v, %v", result, err)
			}
		})
	}
}
