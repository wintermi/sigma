// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"path/filepath"
	"testing"

	"github.com/wintermi/sigma"
)

// An explicit Bedrock endpoint names its region, so a request with no other
// region source can still be signed. Before the fix only the model's catalog
// endpoint supplied a region, so WithEndpoint without AWS_REGION failed with
// "region is required", and FIPS hosts were not recognized.
// Not parallel: it clears the AWS region environment variables.
func TestBedrockRegionFromExplicitEndpoint(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	// Keep the shared config file's region out of the fallback.
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "missing"))

	model := sigma.Model{ID: "anthropic.claude-test", Provider: sigma.ProviderAmazonBedrock, API: sigma.APIBedrockConverseStream}
	for endpoint, want := range map[string]string{
		"https://bedrock-runtime.eu-west-1.amazonaws.com":      "eu-west-1",
		"https://bedrock-runtime-fips.us-east-1.amazonaws.com": "us-east-1",
		"https://bedrock-runtime.cn-north-1.amazonaws.com.cn":  "cn-north-1",
	} {
		config := effectiveConfig(Config{Endpoint: endpoint}, model, sigma.Options{})
		if config.Region != want {
			t.Errorf("%s: region = %q, want %q", endpoint, config.Region, want)
		}
	}
}

// China regions are served from amazonaws.com.cn. Before the fix the default
// endpoint for a cn- region, as an aws-cn ARN supplies, used amazonaws.com.
func TestBedrockDefaultEndpointForChinaRegions(t *testing.T) {
	t.Parallel()

	for region, want := range map[string]string{
		"us-east-1":  "https://bedrock-runtime.us-east-1.amazonaws.com/model/m/converse-stream",
		"cn-north-1": "https://bedrock-runtime.cn-north-1.amazonaws.com.cn/model/m/converse-stream",
	} {
		if got := bedrockConverseStreamURL(Config{Region: region}, "m"); got != want {
			t.Errorf("%s: URL = %q, want %q", region, got, want)
		}
	}
}
