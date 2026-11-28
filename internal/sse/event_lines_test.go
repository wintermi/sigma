// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sse

import (
	"context"
	"strings"
	"testing"
)

// Events keep their builder's lines without a copy, so a later event must not
// reuse and overwrite an earlier event's lines.
func TestEventLinesAreNotOverwrittenByLaterEvents(t *testing.T) {
	t.Parallel()

	var events []Event
	err := Parse(context.Background(), strings.NewReader("event: first\ndata: one\n\nevent: second\ndata: two\n\n"), func(event Event) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if got := events[0].Lines[0].Value; got != "first" {
		t.Fatalf("first event's first line = %q after the second event, want %q", got, "first")
	}
	if got := events[0].Lines[1].Value; got != "one" {
		t.Fatalf("first event's second line = %q after the second event, want %q", got, "one")
	}
}
