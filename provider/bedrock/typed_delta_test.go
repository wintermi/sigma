// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"encoding/json"
	"reflect"
	"testing"
)

// contentBlockDelta frames are decoded into a struct instead of maps, so the
// typed path must convert every payload as the map path does, or decline it.
func TestTypedDeltaEventMatchesMapDecoding(t *testing.T) {
	t.Parallel()

	for _, payload := range []string{
		`{"contentBlockIndex":0,"delta":{"text":"hello"}}`,
		`{"contentBlockIndex":2,"delta":{"toolUse":{"input":"{\"path\":"}}}`,
		`{"contentBlockIndex":1,"delta":{"reasoningContent":{"text":"think","signature":"sig"}}}`,
		`{"contentBlockIndex":1,"delta":{"reasoningContent":{"reasoningText":{"text":"wrapped","signature":"s2"},"text":"outer"}}}`,
		`{"contentBlockIndex":1,"delta":{"reasoningContent":{"redactedContent":"opaque"}}}`,
		`{"contentBlockIndex":3.0,"delta":{"text":7,"toolUse":{"input":null}}}`,
		`{"contentBlockIndex":"4","delta":null}`,
		`{"delta":{"reasoningContent":{"reasoningText":null}}}`,
		`{}`,
		`null`,
		`{"contentBlockIndex":0,"delta":"unexpected"}`,
	} {
		var generic map[string]any
		if err := json.Unmarshal([]byte(payload), &generic); err != nil {
			t.Fatalf("%s: Unmarshal returned error: %v", payload, err)
		}
		want := deltaEvent(generic)
		got, ok := typedDeltaEvent([]byte(payload))
		if !ok {
			continue // the map path handles payloads the struct declines
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: typed = %+v, want the map path's %+v", payload, got, want)
		}
	}
	if _, ok := typedDeltaEvent([]byte(`{"contentBlockIndex":0,"delta":"unexpected"}`)); ok {
		t.Fatal("typed path accepted a delta that is not an object")
	}
}
