// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

func TestEventKindPredicates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind         sigma.EventKind
		wantTerminal bool
		wantStart    bool
		wantDelta    bool
	}{
		{kind: sigma.EventKindStart, wantStart: true},
		{kind: sigma.EventKindTextStart, wantStart: true},
		{kind: sigma.EventKindTextDelta, wantDelta: true},
		{kind: sigma.EventKindTextEnd},
		{kind: sigma.EventKindThinkingStart, wantStart: true},
		{kind: sigma.EventKindThinkingDelta, wantDelta: true},
		{kind: sigma.EventKindThinkingEnd},
		{kind: sigma.EventKindToolCallStart, wantStart: true},
		{kind: sigma.EventKindToolCallDelta, wantDelta: true},
		{kind: sigma.EventKindToolCallEnd},
		{kind: sigma.EventKindImageStart, wantStart: true},
		{kind: sigma.EventKindImageDelta, wantDelta: true},
		{kind: sigma.EventKindImageEnd},
		{kind: sigma.EventKindDone, wantTerminal: true},
		{kind: sigma.EventKindError, wantTerminal: true},
	}

	for _, tt := range tests {
		t.Run(tt.kind.String(), func(t *testing.T) {
			t.Parallel()

			event := sigma.Event{Kind: tt.kind}
			if got := tt.kind.IsTerminal(); got != tt.wantTerminal {
				t.Fatalf("kind IsTerminal() = %v, want %v", got, tt.wantTerminal)
			}
			if got := event.IsTerminal(); got != tt.wantTerminal {
				t.Fatalf("event IsTerminal() = %v, want %v", got, tt.wantTerminal)
			}
			if got := event.IsStart(); got != tt.wantStart {
				t.Fatalf("IsStart() = %v, want %v", got, tt.wantStart)
			}
			if got := event.IsDelta(); got != tt.wantDelta {
				t.Fatalf("IsDelta() = %v, want %v", got, tt.wantDelta)
			}
		})
	}
}

func intPtr(value int) *int {
	return &value
}
