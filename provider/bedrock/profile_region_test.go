// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"os"
	"path/filepath"
	"testing"
)

// Profile regions live only in the shared config file. Without a home
// directory or AWS_CONFIG_FILE there is no config file, so a region in the
// credentials file must not be read in its place.
func TestProfileRegionIgnoresCredentialsFile(t *testing.T) {
	credentials := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(credentials, []byte("[default]\nregion = us-west-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", "")
	t.Setenv("AWS_CONFIG_FILE", "")
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentials)

	if got := profileRegion(); got != "" {
		t.Fatalf("profileRegion() = %q, want none from the credentials file", got)
	}
}

// The parsed region is cached, so an edited config file must still be read
// again on the next request.
func TestProfileRegionFollowsConfigFileChanges(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config")
	t.Setenv("AWS_CONFIG_FILE", config)
	t.Setenv("AWS_PROFILE", "")
	for _, region := range []string{"us-west-2", "ap-southeast-2"} {
		if err := os.WriteFile(config, []byte("[default]\nregion = "+region+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := profileRegion(); got != region {
			t.Fatalf("profileRegion() = %q, want %q", got, region)
		}
	}
}
