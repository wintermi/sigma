// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package openai

import (
	"testing"

	"github.com/wintermi/sigma"
)

// Azure resources are configured per deployment, commonly through the
// environment. Before the fix the Azure environment variables were not read,
// so a built-in Azure model without an explicit endpoint failed with
// "endpoint is required". Not parallel: it sets environment variables.
func TestAzureResponsesConfigFromEnvironment(t *testing.T) {
	model, ok := sigma.DefaultRegistry().Model(sigma.ProviderAzureOpenAIResponses, "gpt-4.1")
	if !ok {
		t.Fatal("azure-openai-responses/gpt-4.1 is not in the catalog")
	}
	provider := NewAzureResponsesProvider()

	t.Setenv("AZURE_OPENAI_BASE_URL", "")
	t.Setenv("AZURE_OPENAI_RESOURCE_NAME", "my-resource")
	t.Setenv("AZURE_OPENAI_DEPLOYMENT_NAME_MAP", "gpt-4o=other, gpt-4.1 = prod-gpt41")
	t.Setenv("AZURE_OPENAI_API_VERSION", "preview")
	config, err := provider.config(model, sigma.Options{})
	if err != nil {
		t.Fatalf("config returned error: %v", err)
	}
	if config.endpoint != "https://my-resource.openai.azure.com" || config.deployment != "prod-gpt41" || config.apiVersion != "preview" {
		t.Fatalf("config = %q %q %q, want the environment's resource, deployment, and API version", config.endpoint, config.deployment, config.apiVersion)
	}

	// An explicit base URL wins over the resource name, and request options
	// win over the environment.
	t.Setenv("AZURE_OPENAI_BASE_URL", "https://gateway.example/aoai")
	config, err = provider.config(model, sigma.Options{ProviderOptions: map[sigma.ProviderID]map[string]any{
		model.Provider: {azureOptionDeployment: "from-request"},
	}})
	if err != nil {
		t.Fatalf("config returned error: %v", err)
	}
	if config.endpoint != "https://gateway.example/aoai" || config.deployment != "from-request" {
		t.Fatalf("config = %q %q, want the base URL and the request deployment", config.endpoint, config.deployment)
	}
}
