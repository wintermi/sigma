// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/sigmatest"
)

// A case that times out reports how many stream events had arrived, which
// tells a request that got no response apart from a stream that stalled.
// Before the change the error was only "context deadline exceeded".
func TestCaseTimeoutReportsStreamEventsReceived(t *testing.T) {
	t.Parallel()

	probe := singleTurnCase("basic_text", "plain streaming text", basicRequest("Reply."), nil)
	route := openAICompatibleSigmatestProbeRoute(t, []probeCase{probe}, sigmatest.Script{WaitForCancel: true})
	results := collectProbeModel(context.Background(), route, "test", routeCredential{apiKey: "fake"}, config{caseTimeout: 50 * time.Millisecond})
	if len(results) != 1 {
		t.Fatalf("results = %+v, want one", results)
	}
	if results[0].Outcome != "upstream_availability" || !strings.Contains(results[0].Error, "after 0 stream events") {
		t.Fatalf("result = %+v, want an upstream timeout after 0 stream events", results[0])
	}
}

// Counting events must not change what a case gets back: Collect on the
// drained stream returns Complete's final message.
func TestCollectAfterDrainingEventsMatchesComplete(t *testing.T) {
	t.Parallel()

	index := 0
	script := sigmatest.Script{
		Events: []sigma.Event{
			{Kind: sigma.EventKindTextStart, ContentIndex: &index},
			{Kind: sigma.EventKindTextDelta, ContentIndex: &index, DeltaText: "ok"},
			{Kind: sigma.EventKindTextEnd, ContentIndex: &index, Text: "ok"},
		},
		Final: sigma.AssistantMessage{Content: []sigma.ContentBlock{sigma.Text("ok")}},
	}
	provider := sigmatest.NewFauxProvider(script, script)
	registry, err := sigmatest.Registry(provider)
	if err != nil {
		t.Fatal(err)
	}
	client := sigma.NewClient(sigma.WithRegistry(registry))
	req := basicRequest("Reply.")

	stream := client.Stream(context.Background(), sigmatest.TextModel(), req)
	events := drainStreamEvents(stream)
	counted, err := sigma.Collect(context.Background(), stream)
	if err != nil {
		t.Fatalf("Collect after draining returned error: %v", err)
	}
	completed, err := client.Complete(context.Background(), sigmatest.TextModel(), req)
	if err != nil {
		t.Fatalf("Complete returned error: %v", err)
	}
	if events != 3 {
		t.Fatalf("events = %d, want 3", events)
	}
	if counted.StopReason != completed.StopReason || len(counted.Content) != 1 || counted.Content[0].Text != completed.Content[0].Text {
		t.Fatalf("counted final = %+v, want Complete's %+v", counted, completed)
	}
}
