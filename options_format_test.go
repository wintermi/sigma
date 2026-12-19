// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"fmt"
	"strings"
	"testing"
)

// Options, BedrockOptions, and auth resolutions are commonly logged; no fmt
// verb may print API keys, bearer tokens, authorization headers, provider
// environment values, or credential-bearing URLs in provider options.
func TestOptionsAndAuthResolutionRedactSecrets(t *testing.T) {
	t.Parallel()
	const secret = "sk-test-secret-value-1234567890"
	const bearerSecret = "bedrock-bearer-secret-987654321"
	bedrockOpts := BedrockOptions{
		BearerToken:   bearerSecret,
		StopSequences: []string{"END"},
	}
	opts := Options{
		APIKey:    secret,
		Headers:   map[string]string{"Authorization": "Bearer " + secret},
		SessionID: "session-1",
		ProviderOptions: map[ProviderID]map[string]any{
			ProviderOpenAI: {"base_url": "https://proxy.example/v1?api_key=" + secret},
		},
		BedrockOptions: &bedrockOpts,
	}
	resolution := AuthResolution{
		Credential:  Credential{Type: CredentialTypeAPIKey, Value: secret},
		ProviderEnv: map[string]string{"OPENAI_API_KEY": secret},
		Headers:     map[string]string{"x-api-key": secret},
		BaseURL:     "https://api.example.test?api_key=" + secret,
		ProviderOptions: map[string]any{
			"endpoint": "https://proxy.example/messages?access_token=" + secret,
		},
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, value := range []any{opts, &opts, bedrockOpts, &bedrockOpts, resolution, &resolution} {
			out := fmt.Sprintf(verb, value)
			if strings.Contains(out, secret) || strings.Contains(out, bearerSecret) {
				t.Fatalf("%s of %T printed a secret: %s", verb, value, out)
			}
		}
	}
	if out := fmt.Sprintf("%+v", opts); !strings.Contains(out, "session-1") {
		t.Fatalf("%%+v dropped other fields: %s", out)
	}
	if out := fmt.Sprintf("%+v", bedrockOpts); !strings.Contains(out, "END") {
		t.Fatalf("%%+v dropped BedrockOptions fields: %s", out)
	}
	if out := fmt.Sprintf("%+v", resolution); !strings.Contains(out, "https://api.example.test") {
		t.Fatalf("%%+v dropped other fields: %s", out)
	}
}

func TestOptionsAndAuthResolutionRedactOpaqueSecretsUnderSensitiveKeys(t *testing.T) {
	t.Parallel()

	secrets := []string{
		"opaque-bearer-123",
		"opaque-apikey-456",
		"opaque-aws-secret-789",
		"opaque-auth-header-000",
	}
	opts := Options{
		ProviderOptions: map[ProviderID]map[string]any{
			ProviderAmazonBedrock: {
				"bearer_token":      secrets[0],
				"secret_access_key": secrets[2],
				"region":            "us-east-1",
			},
			ProviderOpenAI: {
				"nested": map[string]any{
					"apiKey":        secrets[1],
					"authorization": secrets[3],
				},
			},
		},
	}
	resolution := AuthResolution{
		ProviderOptions: map[string]any{
			"bearerToken": secrets[0],
			"api_key":     secrets[1],
		},
	}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		for _, value := range []any{opts, &opts, resolution, &resolution} {
			out := fmt.Sprintf(verb, value)
			for _, secret := range secrets {
				if strings.Contains(out, secret) {
					t.Fatalf("%s of %T leaked %q: %s", verb, value, secret, out)
				}
			}
		}
	}
	if out := fmt.Sprintf("%+v", opts); !strings.Contains(out, "us-east-1") {
		t.Fatalf("%%+v dropped non-sensitive region field: %s", out)
	}
}
