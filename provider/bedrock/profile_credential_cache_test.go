// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wintermi/sigma"
)

// An explicit AWS_PROFILE used to read and parse the shared credentials file
// on every request, unlike the rest of the default chain. Its credentials are
// now cached under the same fingerprint, so a request does not touch the file.
func TestDefaultCredentialDetectorCachesExplicitProfileCredentials(t *testing.T) {
	clearAWSCredentialEnv(t)
	t.Setenv("AWS_PROFILE", "dev")
	credentialsFile := filepath.Join(t.TempDir(), "credentials")
	writeProfile := func(accessKey string) {
		t.Helper()
		content := "[dev]\naws_access_key_id = " + accessKey + "\naws_secret_access_key = secret\n"
		if err := os.WriteFile(credentialsFile, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsFile)
	detect := func() string {
		t.Helper()
		info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
			Region:           "us-east-1",
			CredentialSource: CredentialSourceDefaultChain,
		})
		if err != nil {
			t.Fatalf("Detect returned error: %v", err)
		}
		return info.AccessKeyID
	}

	writeProfile("AKIA_FIRST")
	if got := detect(); got != "AKIA_FIRST" {
		t.Fatalf("access key = %q, want AKIA_FIRST", got)
	}
	writeProfile("AKIA_SECOND")
	if got := detect(); got != "AKIA_FIRST" {
		t.Fatalf("access key = %q, want the cached AKIA_FIRST without rereading the file", got)
	}
}
