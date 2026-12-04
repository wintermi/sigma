// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wintermi/sigma"
)

// An explicit AWS_PROFILE that gets its credentials from SSO, a credential
// process, or an assumed role must not fall through to the instance role and
// sign as another identity. A profile that names no credential source, such
// as one that only sets a region, still continues the chain, as in the AWS
// SDKs.
func TestDefaultCredentialDetectorStopsAtUnresolvableProfiles(t *testing.T) {
	var imdsCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		imdsCalls.Add(1)
		switch r.URL.Path {
		case "/latest/api/token":
			_, _ = io.WriteString(w, "imds-token")
		case "/latest/meta-data/iam/security-credentials/":
			_, _ = io.WriteString(w, "instance-role")
		default:
			_, _ = io.WriteString(w, `{"AccessKeyId":"AKIA_INSTANCE","SecretAccessKey":"instance-secret"}`)
		}
	}))
	t.Cleanup(server.Close)

	configFile := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(configFile, []byte(`[profile sso]
sso_session = corp
sso_account_id = 111122223333
region = us-west-2

[profile process]
credential_process = /usr/local/bin/creds

[profile assumed]
role_arn = arn:aws:iam::111122223333:role/app
credential_source = Ec2InstanceMetadata

[profile region-only]
region = us-west-2
`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		profile string
		setting string
	}{
		{profile: "sso", setting: "sso_session"},
		{profile: "process", setting: "credential_process"},
		{profile: "assumed", setting: "role_arn"},
		{profile: "region-only"},
	} {
		t.Run(tt.profile, func(t *testing.T) {
			clearAWSCredentialEnv(t)
			t.Setenv("AWS_CONFIG_FILE", configFile)
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
			t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", server.URL)
			t.Setenv("AWS_PROFILE", tt.profile)
			imdsCalls.Store(0)

			info, err := (DefaultCredentialDetector{}).Detect(context.Background(), bedrockTestModel(sigma.ProviderAmazonBedrock), sigma.Options{}, Config{
				Region:           "us-east-1",
				CredentialSource: CredentialSourceDefaultChain,
			})
			if tt.setting == "" {
				if err != nil || info.AccessKeyID != "AKIA_INSTANCE" {
					t.Fatalf("Detect = %+v, %v; want the instance credentials", info, err)
				}
				return
			}
			if !errors.Is(err, sigma.ErrCredentialUnavailable) || !strings.Contains(err.Error(), tt.setting) {
				t.Fatalf("Detect = %+v, %v; want credentials unavailable naming %s", info, err, tt.setting)
			}
			if calls := imdsCalls.Load(); calls != 0 {
				t.Fatalf("instance metadata requests = %d, want none", calls)
			}
		})
	}
}
