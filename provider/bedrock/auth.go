// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package bedrock

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wintermi/sigma"
	"github.com/wintermi/sigma/internal/safehttp"
)

// CredentialSource identifies how the Bedrock provider should find AWS credentials.
type CredentialSource string

const (
	// CredentialSourceAuto checks sigma's auth resolver first, then the AWS default chain.
	CredentialSourceAuto CredentialSource = ""
	// CredentialSourceDefaultChain uses the documented stdlib AWS credential chain.
	CredentialSourceDefaultChain CredentialSource = "default-chain"
	// CredentialSourceAuthResolver uses sigma.Options.AuthResolver only.
	CredentialSourceAuthResolver CredentialSource = "auth-resolver"
	// CredentialSourceBearerToken uses an explicit request-scoped bearer token.
	CredentialSourceBearerToken CredentialSource = "bearer-token"
	// CredentialSourceStaticCredentials uses request-scoped static AWS credentials.
	CredentialSourceStaticCredentials CredentialSource = "static-credentials"
)

// CredentialInfo is diagnostic-safe AWS credential metadata plus optional static
// credential fields for the HTTP transport.
type CredentialInfo struct {
	Source          CredentialSource
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	BearerToken     string
	// Expiration is the credential expiry reported by STS, ECS, or IMDS.
	// Zero means the source did not report an expiry.
	Expiration time.Time
}

// String returns a redacted credential description.
func (c CredentialInfo) String() string {
	source := string(c.Source)
	if source == "" {
		source = string(CredentialSourceAuto)
	}
	if c.AccessKeyID == "" {
		return "bedrock credential source=" + source
	}
	return "bedrock credential source=" + source + " access_key_id=" + redactAccessKey(c.AccessKeyID)
}

// Format prevents fmt from printing secrets with struct formatting verbs.
func (c CredentialInfo) Format(state fmt.State, verb rune) {
	_, _ = io.WriteString(state, c.String())
}

// CredentialDetector detects AWS credentials without exposing AWS SDK types in
// the provider's fakeable client seam.
type CredentialDetector interface {
	Detect(context.Context, sigma.Model, sigma.Options, Config) (CredentialInfo, error)
}

// DefaultCredentialDetector uses sigma auth callbacks and a stdlib AWS
// credential chain.
type DefaultCredentialDetector struct{}

// Detect resolves Bedrock credentials according to config.
func (DefaultCredentialDetector) Detect(ctx context.Context, model sigma.Model, opts sigma.Options, bedrockConfig Config) (CredentialInfo, error) {
	if opts.BedrockOptions != nil && opts.BedrockOptions.BearerToken != "" {
		return CredentialInfo{
			Source:      CredentialSourceBearerToken,
			BearerToken: opts.BedrockOptions.BearerToken,
		}, nil
	}
	source := bedrockConfig.CredentialSource
	switch source {
	case CredentialSourceAuthResolver:
		return authResolverCredential(ctx, model, opts)
	case CredentialSourceDefaultChain:
		return defaultChainCredential(ctx, model, opts, bedrockConfig)
	case CredentialSourceAuto:
		// Request static credentials are scoped to the request, so they win
		// over the auth resolver, as a request API key does.
		if _, ok := requestStaticCredentials(opts, model.Provider); ok {
			return defaultChainCredential(ctx, model, opts, bedrockConfig)
		}
		credential, err := authResolverCredential(ctx, model, opts)
		if err == nil {
			return credential, nil
		}
		if !errors.Is(err, sigma.ErrCredentialUnavailable) {
			return CredentialInfo{}, err
		}
		return defaultChainCredential(ctx, model, opts, bedrockConfig)
	default:
		return CredentialInfo{}, credentialError("bedrock converse stream: unsupported credential source", nil, bedrockConfig, []string{string(source)})
	}
}

func authResolverCredential(ctx context.Context, model sigma.Model, opts sigma.Options) (CredentialInfo, error) {
	if opts.AuthResolver == nil {
		return CredentialInfo{}, credentialError("bedrock converse stream: auth resolver is required", sigma.ErrCredentialUnavailable, Config{}, []string{"auth-resolver"})
	}
	credential, err := opts.AuthResolver.Resolve(ctx, model, opts)
	if err != nil {
		return CredentialInfo{}, err
	}
	info := CredentialInfo{
		Source:       CredentialSourceAuthResolver,
		SessionToken: stringMetadata(credential.Metadata, "sessionToken"),
		BearerToken:  stringMetadata(credential.Metadata, "bearerToken"),
	}
	if credential.Source != "" {
		info.Source = CredentialSource(credential.Source)
	}
	info.AccessKeyID = firstNonEmpty(
		stringMetadata(credential.Metadata, "accessKeyID"),
		stringMetadata(credential.Metadata, "access_key_id"),
	)
	secretAccessKey := firstNonEmpty(
		stringMetadata(credential.Metadata, "secretAccessKey"),
		stringMetadata(credential.Metadata, "secret_access_key"),
	)
	if credential.Type == sigma.CredentialTypeOAuthToken && info.BearerToken == "" {
		info.BearerToken = credential.Value
	}
	if credential.Type == sigma.CredentialTypeAPIKey && info.BearerToken == "" && info.AccessKeyID == "" && secretAccessKey == "" {
		info.BearerToken = credential.Value
	}
	if info.BearerToken == "" {
		info.SecretAccessKey = firstNonEmpty(secretAccessKey, credential.Value)
	}
	if info.BearerToken == "" && (info.AccessKeyID == "" || info.SecretAccessKey == "") {
		return CredentialInfo{}, credentialError("bedrock converse stream: auth resolver returned incomplete AWS credentials", sigma.ErrCredentialUnavailable, Config{}, []string{"auth-resolver"})
	}
	return info, nil
}

func defaultChainCredential(ctx context.Context, model sigma.Model, opts sigma.Options, bedrockConfig Config) (CredentialInfo, error) {
	if bedrockConfig.Region == "" {
		return CredentialInfo{}, credentialError("bedrock converse stream: region is required", nil, bedrockConfig, []string{"region"})
	}
	if credentials, ok := requestStaticCredentials(opts, model.Provider); ok {
		if credentials.AccessKeyID == "" || credentials.SecretAccessKey == "" {
			return CredentialInfo{}, credentialError("bedrock converse stream: request static credentials are incomplete", sigma.ErrCredentialUnavailable, bedrockConfig, []string{"request:static-credentials"})
		}
		return CredentialInfo{
			Source:          CredentialSourceStaticCredentials,
			AccessKeyID:     credentials.AccessKeyID,
			SessionToken:    credentials.SessionToken,
			SecretAccessKey: credentials.SecretAccessKey,
		}, nil
	}
	if bearer := os.Getenv("AWS_BEARER_TOKEN_BEDROCK"); bearer != "" {
		return CredentialInfo{
			Source:      CredentialSourceDefaultChain,
			BearerToken: bearer,
		}, nil
	}
	// An explicit AWS_PROFILE replaces ambient static keys, as in the AWS SDK
	// default chains: a profile without static keys, such as an SSO or
	// credential_process profile, must not sign with whatever keys happen to
	// be in the environment. Its credentials are cached like the rest of the
	// chain; the fingerprint includes AWS_PROFILE and the file locations.
	if os.Getenv("AWS_PROFILE") == "" {
		if credentials, ok := envAWSCredentials(); ok {
			return credentials, nil
		}
	}
	fingerprint := awsCredentialEnvFingerprint()
	now := time.Now()
	if credentials, ok := defaultChainCredentialCache.get(fingerprint, now); ok {
		return credentials, nil
	}
	if credentials, ok := profileAWSCredentials(); ok {
		defaultChainCredentialCache.put(fingerprint, credentials, now)
		return credentials, nil
	}
	// An explicit profile that gets its credentials from SSO, a credential
	// process, or an assumed role names an identity sigma cannot resolve. The
	// container, web identity, and instance sources would sign as another
	// identity, so stop here.
	if profile := os.Getenv("AWS_PROFILE"); profile != "" {
		if key, ok := unresolvableProfileSetting(awsCredentialFiles(), profile); ok {
			return CredentialInfo{}, credentialError("bedrock converse stream: unsupported AWS profile credentials", sigma.ErrCredentialUnavailable, bedrockConfig, []string{
				"profile:" + profile + ":" + key + " (unsupported)",
			})
		}
	}
	client := safehttp.Client(bedrockHTTPClient(opts))
	metadataClient := safehttp.Client(metadataHTTPClient(opts))
	// A configured ECS or web-identity source is committed to once its
	// environment variables are present: a fetch failure surfaces instead of
	// silently falling through to IMDS and signing with the wrong role.
	if credentials, configured, err := ecsCredentials(ctx, metadataClient); err != nil {
		return CredentialInfo{}, credentialError("bedrock converse stream: fetch ECS container credentials", err, bedrockConfig, nil)
	} else if configured {
		defaultChainCredentialCache.put(fingerprint, credentials, now)
		return credentials, nil
	}
	if credentials, configured, err := webIdentityCredentials(ctx, client); err != nil {
		return CredentialInfo{}, credentialError("bedrock converse stream: assume role with web identity", err, bedrockConfig, nil)
	} else if configured {
		defaultChainCredentialCache.put(fingerprint, credentials, now)
		return credentials, nil
	}
	if !imdsUnavailable.active(fingerprint, now) {
		credentials, ok, answered := imdsCredentials(ctx, metadataClient)
		if ok {
			imdsUnavailable.reset(fingerprint)
			defaultChainCredentialCache.put(fingerprint, credentials, now)
			return credentials, nil
		}
		// Off EC2 the lookup only ends at its timeouts or a refused
		// connection, so remember a service that keeps not answering rather
		// than wait again on every request. An HTTP error, such as throttling,
		// is a transient failure of a present service, and a canceled request
		// says nothing about the service.
		switch {
		case answered:
			imdsUnavailable.reset(fingerprint)
		case ctx.Err() == nil:
			imdsUnavailable.record(fingerprint, now)
		}
	}
	return CredentialInfo{}, credentialError("bedrock converse stream: retrieve AWS credentials", sigma.ErrCredentialUnavailable, bedrockConfig, []string{
		"env:AWS_BEARER_TOKEN_BEDROCK",
		"env:AWS_ACCESS_KEY_ID",
		"env:AWS_SECRET_ACCESS_KEY",
		"env:AWS_PROFILE",
		"env:AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
		"env:AWS_CONTAINER_CREDENTIALS_FULL_URI",
		"env:AWS_WEB_IDENTITY_TOKEN_FILE",
		"imds",
	})
}

const (
	// awsCredentialFetchTimeout bounds ECS and STS credential requests.
	awsCredentialFetchTimeout = 10 * time.Second
	// imdsRequestTimeout bounds each IMDS request; the metadata service is
	// link-local and answers in milliseconds when present.
	imdsRequestTimeout = time.Second
	// awsCredentialCacheTTL caches credentials that report no expiry.
	awsCredentialCacheTTL = 15 * time.Minute
	// awsCredentialRefreshSkew refreshes expiring credentials early.
	awsCredentialRefreshSkew = 5 * time.Minute
	// imdsUnavailableTTL skips the instance metadata service after it gave no
	// answer imdsUnavailableMisses times in a row.
	imdsUnavailableTTL = time.Minute
	// imdsUnavailableMisses is how many unanswered lookups in a row mark the
	// service absent. A timeout looks the same on and off EC2, so one slow
	// lookup on EC2 must not stop credential lookups for the whole TTL.
	imdsUnavailableMisses = 2
)

// imdsMissCache records that the instance metadata service did not answer for
// a credential environment.
type imdsMissCache struct {
	mu          sync.Mutex
	fingerprint string
	misses      int
	until       time.Time
}

var imdsUnavailable imdsMissCache

func (c *imdsMissCache) active(fingerprint string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fingerprint == fingerprint && now.Before(c.until)
}

// record counts an unanswered lookup and starts skipping the service once
// imdsUnavailableMisses have happened in a row.
func (c *imdsMissCache) record(fingerprint string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fingerprint != fingerprint {
		c.fingerprint, c.misses, c.until = fingerprint, 0, time.Time{}
	}
	c.misses++
	if c.misses >= imdsUnavailableMisses {
		c.until = now.Add(imdsUnavailableTTL)
	}
}

// reset clears the unanswered count after the service answers.
func (c *imdsMissCache) reset(fingerprint string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fingerprint == fingerprint {
		c.misses, c.until = 0, time.Time{}
	}
}

// awsCredentialCache caches the resolved default-chain credential so the
// profile, ECS, STS, and IMDS lookups do not run on every request. Entries are
// keyed by a fingerprint of the credential environment so configuration
// changes invalidate the cache.
type awsCredentialCache struct {
	mu          sync.Mutex
	fingerprint string
	info        CredentialInfo
	expiresAt   time.Time
	valid       bool
}

var defaultChainCredentialCache awsCredentialCache

func (c *awsCredentialCache) get(fingerprint string, now time.Time) (CredentialInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.valid || c.fingerprint != fingerprint || !now.Before(c.expiresAt) {
		return CredentialInfo{}, false
	}
	return c.info, true
}

func (c *awsCredentialCache) put(fingerprint string, info CredentialInfo, now time.Time) {
	expiresAt := now.Add(awsCredentialCacheTTL)
	if !info.Expiration.IsZero() {
		expiresAt = info.Expiration.Add(-awsCredentialRefreshSkew)
		if !expiresAt.After(now) {
			return
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fingerprint = fingerprint
	c.info = info
	c.expiresAt = expiresAt
	c.valid = true
}

func awsCredentialEnvFingerprint() string {
	var builder strings.Builder
	for _, key := range []string{
		"AWS_PROFILE",
		"AWS_SHARED_CREDENTIALS_FILE",
		"AWS_CONFIG_FILE",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
		"AWS_WEB_IDENTITY_TOKEN_FILE",
		"AWS_ROLE_ARN",
		"AWS_ROLE_SESSION_NAME",
		"AWS_STS_ENDPOINT",
		"AWS_EC2_METADATA_SERVICE_ENDPOINT",
		"AWS_EC2_METADATA_DISABLED",
	} {
		builder.WriteString(key)
		builder.WriteByte('=')
		builder.WriteString(os.Getenv(key))
		builder.WriteByte('\n')
	}
	if home, err := os.UserHomeDir(); err == nil {
		builder.WriteString("HOME=")
		builder.WriteString(home)
		builder.WriteByte('\n')
	}
	// Tools such as aws-vault rewrite the shared files with new session keys,
	// so a changed file must not be served from the cache. A stat per request
	// is far cheaper than reading and parsing the files.
	for _, file := range awsCredentialFiles() {
		builder.WriteString(file)
		if info, err := os.Stat(file); err == nil {
			fmt.Fprintf(&builder, " %d %d", info.ModTime().UnixNano(), info.Size())
		}
		builder.WriteByte('\n')
	}
	return builder.String()
}

func envAWSCredentials() (CredentialInfo, bool) {
	accessKeyID := os.Getenv("AWS_ACCESS_KEY_ID")
	secretAccessKey := os.Getenv("AWS_SECRET_ACCESS_KEY")
	if accessKeyID == "" || secretAccessKey == "" {
		return CredentialInfo{}, false
	}
	return CredentialInfo{
		Source:          CredentialSourceDefaultChain,
		AccessKeyID:     accessKeyID,
		SessionToken:    os.Getenv("AWS_SESSION_TOKEN"),
		SecretAccessKey: secretAccessKey,
	}, true
}

func profileAWSCredentials() (CredentialInfo, bool) {
	profile := os.Getenv("AWS_PROFILE")
	if profile == "" {
		profile = "default"
	}
	return profileAWSCredentialsFromFiles(awsCredentialFiles(), profile)
}

func profileAWSCredentialsFromFiles(files []string, profile string) (CredentialInfo, bool) {
	for _, file := range files {
		values := readAWSProfile(file, profile)
		accessKeyID := values["aws_access_key_id"]
		secretAccessKey := values["aws_secret_access_key"]
		if accessKeyID == "" || secretAccessKey == "" {
			continue
		}
		return CredentialInfo{
			Source:          CredentialSourceDefaultChain,
			AccessKeyID:     accessKeyID,
			SecretAccessKey: secretAccessKey,
			SessionToken:    values["aws_session_token"],
		}, true
	}
	return CredentialInfo{}, false
}

// unresolvableProfileSettings name profile credential sources that sigma does
// not resolve: SSO, a credential process, and assumed roles.
var unresolvableProfileSettings = []string{
	"sso_session",
	"sso_start_url",
	"sso_account_id",
	"credential_process",
	"role_arn",
	"source_profile",
	"credential_source",
	"web_identity_token_file",
}

// unresolvableProfileSetting returns the first setting in profile that names
// a credential source sigma does not resolve.
func unresolvableProfileSetting(files []string, profile string) (string, bool) {
	for _, file := range files {
		values := readAWSProfile(file, profile)
		for _, key := range unresolvableProfileSettings {
			if values[key] != "" {
				return key, true
			}
		}
	}
	return "", false
}

// profileRegion returns the region of the AWS_PROFILE profile, or of the
// default profile, from the shared config file, as the AWS SDKs read it.
func profileRegion() string {
	profile := os.Getenv("AWS_PROFILE")
	if profile == "" {
		profile = "default"
	}
	file := awsConfigFile()
	if file == "" {
		return ""
	}
	info, err := os.Stat(file)
	if err != nil {
		return ""
	}
	// Region lookup runs on every request, so parse the file again only when
	// the profile or the file changes, as the credential cache does.
	key := fmt.Sprintf("%s\n%s %d %d", profile, file, info.ModTime().UnixNano(), info.Size())
	sharedProfileRegion.mu.Lock()
	defer sharedProfileRegion.mu.Unlock()
	if !sharedProfileRegion.valid || sharedProfileRegion.key != key {
		sharedProfileRegion.key = key
		sharedProfileRegion.region = readAWSProfile(file, profile)["region"]
		sharedProfileRegion.valid = true
	}
	return sharedProfileRegion.region
}

// sharedProfileRegion caches the region read from the shared config file.
var sharedProfileRegion struct {
	mu     sync.Mutex
	key    string
	region string
	valid  bool
}

// awsConfigFile returns the shared config file, which alone carries profile
// regions: AWS_CONFIG_FILE, or ~/.aws/config when the home directory is known.
func awsConfigFile() string {
	if file := os.Getenv("AWS_CONFIG_FILE"); file != "" {
		return file
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".aws", "config")
}

func awsCredentialFiles() []string {
	home, _ := os.UserHomeDir()
	return resolveAWSCredentialFiles(home, os.Getenv("AWS_SHARED_CREDENTIALS_FILE"), os.Getenv("AWS_CONFIG_FILE"))
}

func resolveAWSCredentialFiles(home, credentials, config string) []string {
	if home != "" {
		if credentials == "" {
			credentials = filepath.Join(home, ".aws", "credentials")
		}
		if config == "" {
			config = filepath.Join(home, ".aws", "config")
		}
	}
	var files []string
	for _, file := range []string{credentials, config} {
		if file != "" {
			files = append(files, file)
		}
	}
	return files
}

func readAWSProfile(file string, profile string) map[string]string {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	values := make(map[string]string)
	var section string
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.Contains(line, "]") {
			section = strings.TrimSpace(line[1:strings.Index(line, "]")])
			continue
		}
		// The credentials file names sections [name] while the config file
		// names them [profile name]; accept both in one pass.
		if section != profile && section != "profile "+profile {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return values
}

type awsCredentialPayload struct {
	AccessKeyID     string `json:"AccessKeyId"`
	SecretAccessKey string `json:"SecretAccessKey"`
	Token           string `json:"Token"`
	Expiration      string `json:"Expiration"`
}

// directMetadataClient reaches instance and container metadata endpoints
// without a proxy. Go's environment proxy settings bypass only loopback hosts,
// so the default client would send the IMDS session token, the container
// authorization token, and the returned credentials through HTTP_PROXY.
var directMetadataClient = &http.Client{Transport: directMetadataTransport()}

func directMetadataTransport() http.RoundTripper {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	direct := transport.Clone()
	direct.Proxy = nil
	return direct
}

// metadataHTTPClient returns the client for ECS and IMDS credential requests:
// the caller's client when one is configured, otherwise a direct client.
func metadataHTTPClient(opts sigma.Options) *http.Client {
	if opts.HTTPClient != nil {
		return opts.HTTPClient
	}
	return directMetadataClient
}

func ecsCredentials(ctx context.Context, client *http.Client) (CredentialInfo, bool, error) {
	endpoint := os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI")
	if endpoint != "" {
		if err := validateContainerCredentialsURI(endpoint); err != nil {
			return CredentialInfo{}, true, err
		}
	} else {
		if relative := os.Getenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI"); relative != "" {
			endpoint = "http://169.254.170.2" + relative
		}
	}
	if endpoint == "" {
		return CredentialInfo{}, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, awsCredentialFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) // #nosec G704 -- ECS credential endpoints are controlled by AWS container credential env vars.
	if err != nil {
		return CredentialInfo{}, true, err
	}
	if tokenFile := os.Getenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE"); tokenFile != "" {
		data, err := os.ReadFile(tokenFile) // #nosec G703 -- AWS defines this credential-token file path via environment.
		if err != nil {
			return CredentialInfo{}, true, fmt.Errorf("read container authorization token: %w", err)
		}
		req.Header.Set("Authorization", strings.TrimSpace(string(data)))
	} else if token := os.Getenv("AWS_CONTAINER_AUTHORIZATION_TOKEN"); token != "" {
		req.Header.Set("Authorization", token)
	}
	info, err := awsCredentialsFromRequest(client, req)
	if err != nil {
		return CredentialInfo{}, true, err
	}
	return info, true, nil
}

// containerCredentialHosts are the ECS and EKS link-local credential endpoints
// the AWS SDKs allow over plain HTTP.
var containerCredentialHosts = []netip.Addr{
	netip.MustParseAddr("169.254.170.2"),
	netip.MustParseAddr("169.254.170.23"),
	netip.MustParseAddr("fd00:ec2::23"),
}

// validateContainerCredentialsURI applies the AWS SDK rule for
// AWS_CONTAINER_CREDENTIALS_FULL_URI: HTTPS may target any host, while plain
// HTTP must stay on loopback or a container credential endpoint so the
// authorization token is not sent across the network in clear text.
func validateContainerCredentialsURI(endpoint string) error {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("invalid AWS_CONTAINER_CREDENTIALS_FULL_URI: %w", err)
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		host := parsed.Hostname()
		if host == "localhost" {
			return nil
		}
		if addr, err := netip.ParseAddr(host); err == nil && (addr.IsLoopback() || slices.Contains(containerCredentialHosts, addr)) {
			return nil
		}
		return fmt.Errorf("AWS_CONTAINER_CREDENTIALS_FULL_URI host %q must be loopback or a container credential endpoint over plain HTTP", host)
	default:
		return fmt.Errorf("AWS_CONTAINER_CREDENTIALS_FULL_URI scheme %q must be http or https", parsed.Scheme)
	}
}

func webIdentityCredentials(ctx context.Context, client *http.Client) (CredentialInfo, bool, error) {
	tokenFile := os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE")
	roleARN := os.Getenv("AWS_ROLE_ARN")
	if tokenFile == "" || roleARN == "" {
		return CredentialInfo{}, false, nil
	}
	token, err := os.ReadFile(tokenFile) // #nosec G703 -- AWS defines this web-identity token file path via environment.
	if err != nil {
		return CredentialInfo{}, true, fmt.Errorf("read web identity token: %w", err)
	}
	endpoint := os.Getenv("AWS_STS_ENDPOINT")
	if endpoint == "" {
		endpoint = "https://sts.amazonaws.com"
	}
	form := url.Values{}
	form.Set("Action", "AssumeRoleWithWebIdentity")
	form.Set("Version", "2011-06-15")
	form.Set("RoleArn", roleARN)
	form.Set("RoleSessionName", firstNonEmpty(os.Getenv("AWS_ROLE_SESSION_NAME"), "sigma-bedrock"))
	form.Set("WebIdentityToken", strings.TrimSpace(string(token)))
	ctx, cancel := context.WithTimeout(ctx, awsCredentialFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode())) // #nosec G704 -- STS endpoint override follows AWS-compatible environment behavior.
	if err != nil {
		return CredentialInfo{}, true, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req) // #nosec G704 -- STS credential exchange endpoint is AWS-compatible configuration.
	if err != nil {
		return CredentialInfo{}, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return CredentialInfo{}, true, fmt.Errorf("sts assume role with web identity: status %d", resp.StatusCode)
	}
	var decoded struct {
		Result struct {
			Credentials struct {
				AccessKeyID     string `xml:"AccessKeyId"`
				SecretAccessKey string `xml:"SecretAccessKey"`
				SessionToken    string `xml:"SessionToken"`
				Expiration      string `xml:"Expiration"`
			} `xml:"Credentials"`
		} `xml:"AssumeRoleWithWebIdentityResult"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&decoded); err != nil {
		return CredentialInfo{}, true, fmt.Errorf("sts assume role with web identity: decode response: %w", err)
	}
	credentials := decoded.Result.Credentials
	if credentials.AccessKeyID == "" || credentials.SecretAccessKey == "" {
		return CredentialInfo{}, true, errors.New("sts assume role with web identity: response is missing credentials")
	}
	return CredentialInfo{
		Source:          CredentialSourceDefaultChain,
		AccessKeyID:     credentials.AccessKeyID,
		SecretAccessKey: credentials.SecretAccessKey,
		SessionToken:    credentials.SessionToken,
		Expiration:      parseAWSCredentialExpiration(credentials.Expiration),
	}, true, nil
}

// imdsCredentials fetches the instance role's credentials. answered reports
// whether the metadata service sent any HTTP response, which tells a
// transient failure apart from a host with no metadata service.
func imdsCredentials(ctx context.Context, client *http.Client) (info CredentialInfo, ok bool, answered bool) {
	if strings.EqualFold(os.Getenv("AWS_EC2_METADATA_DISABLED"), "true") {
		return CredentialInfo{}, false, false
	}
	endpoint := strings.TrimRight(os.Getenv("AWS_EC2_METADATA_SERVICE_ENDPOINT"), "/")
	if endpoint == "" {
		endpoint = "http://169.254.169.254"
	}
	token, answered := imdsToken(ctx, client, endpoint)
	roleCtx, cancelRole := context.WithTimeout(ctx, imdsRequestTimeout)
	defer cancelRole()
	roleReq, err := http.NewRequestWithContext(roleCtx, http.MethodGet, endpoint+"/latest/meta-data/iam/security-credentials/", nil) // #nosec G704 -- IMDS endpoint is the AWS metadata service or its documented endpoint override.
	if err != nil {
		return CredentialInfo{}, false, answered
	}
	if token != "" {
		roleReq.Header.Set("X-aws-ec2-metadata-token", token)
	}
	resp, err := client.Do(roleReq) // #nosec G704 -- IMDS endpoint is the AWS metadata service or its documented endpoint override.
	if err != nil {
		return CredentialInfo{}, false, answered
	}
	roleData, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return CredentialInfo{}, false, true
	}
	role := strings.TrimSpace(strings.Split(string(roleData), "\n")[0])
	if role == "" {
		return CredentialInfo{}, false, true
	}
	credCtx, cancelCred := context.WithTimeout(ctx, imdsRequestTimeout)
	defer cancelCred()
	credReq, err := http.NewRequestWithContext(credCtx, http.MethodGet, endpoint+"/latest/meta-data/iam/security-credentials/"+url.PathEscape(role), nil) // #nosec G704 -- IMDS endpoint is the AWS metadata service or its documented endpoint override.
	if err != nil {
		return CredentialInfo{}, false, true
	}
	if token != "" {
		credReq.Header.Set("X-aws-ec2-metadata-token", token)
	}
	info, err = awsCredentialsFromRequest(client, credReq)
	if err != nil {
		return CredentialInfo{}, false, true
	}
	return info, true, true
}

// imdsToken requests an IMDSv2 session token; answered reports whether the
// metadata service sent any HTTP response.
func imdsToken(ctx context.Context, client *http.Client, endpoint string) (token string, answered bool) {
	ctx, cancel := context.WithTimeout(ctx, imdsRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint+"/latest/api/token", nil) // #nosec G704 -- IMDS endpoint is the AWS metadata service or its documented endpoint override.
	if err != nil {
		return "", false
	}
	req.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "21600")
	resp, err := client.Do(req) // #nosec G704 -- IMDS endpoint is the AWS metadata service or its documented endpoint override.
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", true
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", true
	}
	return strings.TrimSpace(string(data)), true
}

func awsCredentialsFromRequest(client *http.Client, req *http.Request) (CredentialInfo, error) {
	resp, err := client.Do(req) // #nosec G704 -- credential endpoint request is constructed by default-chain providers above.
	if err != nil {
		return CredentialInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return CredentialInfo{}, fmt.Errorf("credential endpoint returned status %d", resp.StatusCode)
	}
	var decoded awsCredentialPayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&decoded); err != nil {
		return CredentialInfo{}, fmt.Errorf("decode credential response: %w", err)
	}
	if decoded.AccessKeyID == "" || decoded.SecretAccessKey == "" {
		return CredentialInfo{}, errors.New("credential response is missing keys")
	}
	return CredentialInfo{
		Source:          CredentialSourceDefaultChain,
		AccessKeyID:     decoded.AccessKeyID,
		SecretAccessKey: decoded.SecretAccessKey,
		SessionToken:    decoded.Token,
		Expiration:      parseAWSCredentialExpiration(decoded.Expiration),
	}, nil
}

func parseAWSCredentialExpiration(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	expiration, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return expiration
}

func requestStaticCredentials(opts sigma.Options, provider sigma.ProviderID) (StaticCredentials, bool) {
	options := providerOptions(opts, provider)
	value, ok := options[providerOptionRequestStaticCredentials]
	if !ok {
		return StaticCredentials{}, false
	}
	credentials, ok := value.(StaticCredentials)
	if ok {
		return credentials, true
	}
	if credentials, ok := value.(*StaticCredentials); ok && credentials != nil {
		return *credentials, true
	}
	return StaticCredentials{}, false
}

func credentialError(message string, err error, bedrockConfig Config, sources []string) error {
	if len(sources) > 0 || err == nil || errors.Is(err, sigma.ErrCredentialUnavailable) {
		return &sigma.CredentialUnavailableError{
			Provider: sigma.ProviderAmazonBedrock,
			Sources:  appendCredentialSources(sources, bedrockConfig),
		}
	}
	return &sigma.Error{
		Code:    sigma.ErrorProviderResponse,
		Message: message,
		Err:     err,
	}
}

func providerErrorMetadata(err error) (int, string) {
	var providerErr *sigma.ProviderError
	if errors.As(err, &providerErr) {
		return providerErr.StatusCode, providerErr.RequestID
	}
	return 0, ""
}

func appendCredentialSources(sources []string, bedrockConfig Config) []string {
	out := append([]string(nil), sources...)
	if bedrockConfig.Region != "" {
		out = append(out, "region:"+bedrockConfig.Region)
	}
	return out
}

func stringMetadata(metadata map[string]any, key string) string {
	if len(metadata) == 0 {
		return ""
	}
	value, _ := metadata[key].(string)
	return value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func redactAccessKey(value string) string {
	if len(value) <= 4 {
		return "****"
	}
	return value[:2] + "..." + value[len(value)-2:]
}
