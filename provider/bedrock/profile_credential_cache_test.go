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
	"time"

	"github.com/wintermi/sigma"
)

// An explicit AWS_PROFILE used to read and parse the shared credentials file
// on every request. Its credentials are now cached, but tools such as
// aws-vault rewrite the file with new session keys, so a rewritten file must
// be read again at once rather than after the cache expires.
func TestDefaultCredentialDetectorCachesProfileCredentialsUntilTheFileChanges(t *testing.T) {
	clearAWSCredentialEnv(t)
	t.Setenv("AWS_PROFILE", "dev")
	credentialsFile := filepath.Join(t.TempDir(), "credentials")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsFile)
	written := time.Now().Add(-time.Hour)
	writeProfile := func(accessKey string) {
		t.Helper()
		content := "[dev]\naws_access_key_id = " + accessKey + "\naws_secret_access_key = secret\n"
		if err := os.WriteFile(credentialsFile, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile returned error: %v", err)
		}
		// Distinct times keep the test independent of the file system's
		// timestamp resolution.
		written = written.Add(time.Minute)
		if err := os.Chtimes(credentialsFile, written, written); err != nil {
			t.Fatalf("Chtimes returned error: %v", err)
		}
	}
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
	// An unreadable but unchanged file is served from the cache. Root can
	// still read it, which leaves the result the same.
	if err := os.Chmod(credentialsFile, 0); err != nil {
		t.Fatalf("Chmod returned error: %v", err)
	}
	if got := detect(); got != "AKIA_FIRST" {
		t.Fatalf("access key = %q, want the cached AKIA_FIRST", got)
	}
	if err := os.Chmod(credentialsFile, 0o600); err != nil {
		t.Fatalf("Chmod returned error: %v", err)
	}

	writeProfile("AKIA_SECOND")
	if got := detect(); got != "AKIA_SECOND" {
		t.Fatalf("access key = %q, want the rewritten AKIA_SECOND", got)
	}
}
