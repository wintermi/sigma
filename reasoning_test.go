// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma_test

import (
	"testing"

	"github.com/wintermi/sigma"
)

func TestModelThinkingLevels(t *testing.T) {
	t.Parallel()

	type levelCheck struct {
		level         sigma.ThinkingLevel
		supported     bool
		checkProvider bool
		providerValue string
	}

	tests := []struct {
		name           string
		model          sigma.Model
		checkReasoning bool
		wantReasoning  bool
		checks         []levelCheck
	}{
		{
			name: "map controls supported levels",
			model: sigma.Model{
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{
					sigma.ThinkingLevelMinimal: "minimal",
					sigma.ThinkingLevelHigh:    "high",
				},
			},
			checkReasoning: true,
			wantReasoning:  true,
			checks: []levelCheck{
				{level: sigma.ThinkingLevelMinimal, supported: true},
				{level: sigma.ThinkingLevelMedium, supported: false},
				{level: sigma.ThinkingLevelHigh, supported: true, checkProvider: true, providerValue: "high"},
			},
		},
		{
			name: "partial map keeps default levels",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{
					sigma.ThinkingLevelOff:   "none",
					sigma.ThinkingLevelXHigh: "xhigh",
				},
				UnsupportedThinkingLevels: []sigma.ThinkingLevel{sigma.ThinkingLevelMinimal},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevelLow, supported: true, checkProvider: true, providerValue: "low"},
				{level: sigma.ThinkingLevelMedium, supported: true, checkProvider: true, providerValue: "medium"},
				{level: sigma.ThinkingLevelHigh, supported: true, checkProvider: true, providerValue: "high"},
				{level: sigma.ThinkingLevelXHigh, supported: true, checkProvider: true, providerValue: "xhigh"},
				{level: sigma.ThinkingLevelMinimal, supported: false, checkProvider: true},
				{level: sigma.ThinkingLevel("max"), supported: false, checkProvider: true},
			},
		},
		{
			name:  "without map rejects levels above high and typos",
			model: sigma.Model{SupportsThinking: true},
			checks: []levelCheck{
				{level: sigma.ThinkingLevelOff, supported: true},
				{level: sigma.ThinkingLevelMinimal, supported: true},
				{level: sigma.ThinkingLevelHigh, supported: true},
				{level: sigma.ThinkingLevelXHigh, supported: false},
				{level: sigma.ThinkingLevel("max"), supported: false},
				{level: sigma.ThinkingLevel("hgh"), supported: false},
			},
		},
		{
			name: "explicit list rejects unlisted levels",
			model: sigma.Model{
				ThinkingLevels: []sigma.ThinkingLevel{
					sigma.ThinkingLevelLow,
					sigma.ThinkingLevelXHigh,
				},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevelLow, supported: true},
				{level: sigma.ThinkingLevelOff, supported: true},
				{level: sigma.ThinkingLevelHigh, supported: false},
				{level: sigma.ThinkingLevelXHigh, supported: true, checkProvider: true, providerValue: "xhigh"},
			},
		},
		{
			name: "unsupported levels override defaults",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{
					sigma.ThinkingLevelHigh: "high",
				},
				UnsupportedThinkingLevels: []sigma.ThinkingLevel{
					sigma.ThinkingLevelOff,
					sigma.ThinkingLevelLow,
				},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevelOff, supported: false, checkProvider: true},
				{level: sigma.ThinkingLevelLow, supported: false},
				{level: sigma.ThinkingLevelHigh, supported: true},
			},
		},
		{
			name: "custom level via map rejects unmapped typo",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{"custom": "special"},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevel("hgh"), supported: false},
				{level: sigma.ThinkingLevel("custom"), supported: true, checkProvider: true, providerValue: "special"},
			},
		},
		{
			name: "custom level via explicit list",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevels:   []sigma.ThinkingLevel{"custom"},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevel("custom"), supported: true},
			},
		},
		{
			name: "partial map preserves listed custom and extended levels and rejects unlisted",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevels:   []sigma.ThinkingLevel{sigma.ThinkingLevelXHigh, "custom"},
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{sigma.ThinkingLevelOff: "none"},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevelXHigh, supported: true, checkProvider: true, providerValue: "xhigh"},
				{level: sigma.ThinkingLevelMax, supported: false, checkProvider: true},
				{level: sigma.ThinkingLevel("custom"), supported: true, checkProvider: true, providerValue: "custom"},
				{level: sigma.ThinkingLevel("hgh"), supported: false},
			},
		},
		{
			name: "map translation wins over explicit list",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevels:   []sigma.ThinkingLevel{"custom"},
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{
					sigma.ThinkingLevelOff: "none",
					"custom":               "special",
				},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevel("custom"), supported: true, checkProvider: true, providerValue: "special"},
			},
		},
		{
			name: "unsupported list excludes mapped custom level",
			model: sigma.Model{
				SupportsThinking: true,
				ThinkingLevels:   []sigma.ThinkingLevel{"custom"},
				ThinkingLevelMap: map[sigma.ThinkingLevel]string{
					sigma.ThinkingLevelOff: "none",
					"custom":               "special",
				},
				UnsupportedThinkingLevels: []sigma.ThinkingLevel{"custom"},
			},
			checks: []levelCheck{
				{level: sigma.ThinkingLevel("custom"), supported: false, checkProvider: true},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.checkReasoning && tt.model.SupportsReasoning() != tt.wantReasoning {
				t.Fatalf("SupportsReasoning() = %v, want %v", tt.model.SupportsReasoning(), tt.wantReasoning)
			}
			for _, check := range tt.checks {
				if got := tt.model.SupportsThinkingLevel(check.level); got != check.supported {
					t.Fatalf("SupportsThinkingLevel(%q) = %v, want %v", check.level, got, check.supported)
				}
				if check.checkProvider {
					value, ok := tt.model.ProviderThinkingLevel(check.level)
					if ok != check.supported || value != check.providerValue {
						t.Fatalf("ProviderThinkingLevel(%q) = %q, %v; want %q, %v", check.level, value, ok, check.providerValue, check.supported)
					}
				}
			}
		})
	}
}

func TestModelInputCapabilities(t *testing.T) {
	t.Parallel()

	textOnly := sigma.Model{MaxOutputTokens: 4096}
	if !textOnly.SupportsInput(sigma.ContentBlockText) {
		t.Fatal("model without explicit inputs should support text")
	}
	if textOnly.SupportsImages() {
		t.Fatal("model without explicit image input support reported SupportsImages")
	}
	if textOnly.SupportsDocuments() {
		t.Fatal("model without explicit document input support reported SupportsDocuments")
	}
	if got, want := textOnly.MaxOutputTokens, 4096; got != want {
		t.Fatalf("max output tokens = %d, want %d", got, want)
	}

	multimodal := sigma.Model{
		SupportedInputs: []sigma.ContentBlockType{
			sigma.ContentBlockText,
			sigma.ContentBlockImage,
			sigma.ContentBlockDocument,
		},
	}
	if !multimodal.SupportsInput(sigma.ContentBlockImage) {
		t.Fatal("vision model did not support image input")
	}
	if !multimodal.SupportsImages() {
		t.Fatal("vision model did not report SupportsImages")
	}
	if !multimodal.SupportsInput(sigma.ContentBlockDocument) {
		t.Fatal("multimodal model did not support document input")
	}
	if !multimodal.SupportsDocuments() {
		t.Fatal("multimodal model did not report SupportsDocuments")
	}
	if multimodal.SupportsInput(sigma.ContentBlockToolCall) {
		t.Fatal("tool-call content was supported as model input")
	}
}

func TestCacheRetentionHelpers(t *testing.T) {
	t.Parallel()

	if sigma.CacheRetention("").CacheEnabled() {
		t.Fatal("empty cache retention enabled caching")
	}
	if sigma.CacheRetentionNone.CacheEnabled() {
		t.Fatal("none cache retention enabled caching")
	}
	if !sigma.CacheRetentionShort.CacheEnabled() || !sigma.CacheRetentionShort.CacheShortLived() {
		t.Fatal("short cache retention was not short-lived")
	}
	if !sigma.CacheRetentionLong.CacheEnabled() || !sigma.CacheRetentionLong.CacheLongLived() {
		t.Fatal("long cache retention was not long-lived")
	}
	if !sigma.CacheRetentionEphemeral.CacheShortLived() {
		t.Fatal("ephemeral cache retention was not short-lived")
	}
	if !sigma.CacheRetentionPersistent.CacheLongLived() {
		t.Fatal("persistent cache retention was not long-lived")
	}
}
