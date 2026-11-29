// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/wintermi/sigma/internal/oauthvalidity"
	"github.com/wintermi/sigma/internal/redact"
)

// defaultOAuthRefreshBefore refreshes OAuth tokens five minutes before they
// expire, so clock skew or a slow request does not send an expired token.
const defaultOAuthRefreshBefore = 5 * time.Minute

// AuthResolution is provider auth resolved for one model request.
type AuthResolution struct {
	Credential      Credential
	ProviderEnv     map[string]string
	BaseURL         string
	Headers         map[string]string
	ProviderOptions map[string]any
	Source          string
}

// Format prints the resolution with its credential, header values, and
// provider environment values redacted, since environment values can be API
// keys.
func (r AuthResolution) Format(state fmt.State, verb rune) {
	type plain AuthResolution
	redacted := plain(r)
	redacted.Headers = redactedHeaderMap(r.Headers)
	if r.ProviderEnv != nil {
		redacted.ProviderEnv = make(map[string]string, len(r.ProviderEnv))
		for name, value := range r.ProviderEnv {
			redacted.ProviderEnv[name] = redact.Secret(value)
		}
	}
	_, _ = fmt.Fprintf(state, fmt.FormatString(state, verb), redacted)
}

// ProviderAuth describes supported credential flows for one provider.
type ProviderAuth struct {
	APIKey *APIKeyAuth
	OAuth  *OAuthAuth
}

// APIKeyAuth describes stored API-key and environment fallback auth.
type APIKeyAuth struct {
	Name    string
	EnvVars []string
	Resolve APIKeyAuthResolver
}

// APIKeyAuthResolver resolves API-key auth, optionally using a stored credential.
type APIKeyAuthResolver func(context.Context, Model, Options, StoredCredential, bool) (AuthResolution, bool, error)

// OAuthAuth describes a provider OAuth credential flow.
type OAuthAuth struct {
	Name string
	// IsSubscription reports whether this OAuth flow is backed by a provider
	// subscription. It is informational and does not affect auth resolution.
	IsSubscription bool
	RefreshBefore  time.Duration
	Refresh        OAuthRefreshFunc
	Credential     OAuthCredentialFunc
	// BaseURL optionally returns the endpoint a stored credential serves model
	// from, such as a per-account host, as AuthResolution.BaseURL. An explicit
	// request base_url provider option still takes precedence.
	BaseURL OAuthBaseURLFunc
}

// OAuthRefreshFunc refreshes stored OAuth credentials.
type OAuthRefreshFunc func(context.Context, StoredCredential) (StoredCredential, error)

// OAuthBaseURLFunc returns the base URL for model and a stored OAuth
// credential, or "" to keep the model's endpoint.
type OAuthBaseURLFunc func(Model, StoredCredential) string

// OAuthCredentialFunc converts stored OAuth credentials into request credentials.
type OAuthCredentialFunc func(context.Context, Model, Options, StoredCredential) (Credential, error)

// EnvironmentAPIKeyAuth constructs API-key auth that prefers a stored key and
// falls back to ordered environment variables.
func EnvironmentAPIKeyAuth(name string, envVars ...string) *APIKeyAuth {
	return &APIKeyAuth{
		Name:    name,
		EnvVars: append([]string(nil), envVars...),
		Resolve: func(_ context.Context, model Model, _ Options, stored StoredCredential, storedOK bool) (AuthResolution, bool, error) {
			if storedOK && stored.Value != "" {
				source := stored.Source
				if source == "" {
					source = "credential-store:" + string(model.Provider)
				}
				return AuthResolution{
					Credential: Credential{
						Type:     CredentialTypeAPIKey,
						Value:    stored.Value,
						Expiry:   stored.Expiry,
						Source:   source,
						Metadata: copyStringAnyMap(stored.Metadata),
					},
					ProviderEnv: copyStringStringMap(stored.ProviderEnv),
					Source:      source,
				}, true, nil
			}
			if storedOK {
				return AuthResolution{}, false, nil
			}

			sources := envVars
			if len(sources) == 0 {
				sources = EnvironmentAuthResolver{}.EnvVars(model)
			}
			for _, source := range sources {
				if value, ok := os.LookupEnv(source); ok && value != "" {
					return AuthResolution{
						Credential: Credential{
							Type:   CredentialTypeAPIKey,
							Value:  value,
							Source: "env:" + source,
						},
						Source: "env:" + source,
					}, true, nil
				}
			}
			return AuthResolution{}, false, nil
		},
	}
}

// StoredCredentialAuthResolver resolves credentials from a CredentialStore.
type StoredCredentialAuthResolver struct {
	Store    CredentialStore
	Registry *Registry
	Fallback AuthResolver
	Now      func() time.Time
}

// Resolve implements AuthResolver.
func (r StoredCredentialAuthResolver) Resolve(ctx context.Context, model Model, opts Options) (Credential, error) {
	resolution, err := r.ResolveAuthResolution(ctx, model, opts)
	if err != nil {
		return Credential{}, err
	}
	return resolution.Credential, nil
}

// ResolveAuthResolution implements AuthResolutionResolver.
func (r StoredCredentialAuthResolver) ResolveAuthResolution(ctx context.Context, model Model, opts Options) (AuthResolution, error) {
	if opts.APIKey != "" {
		credential := Credential{
			Type:   CredentialTypeAPIKey,
			Value:  opts.APIKey,
			Source: "request:api-key",
		}
		return AuthResolution{Credential: credential, Source: credential.Source}, nil
	}
	if r.Store == nil {
		return r.resolveFallbackResolution(ctx, model, opts, "credential-store")
	}

	stored, ok, err := r.Store.ReadCredential(ctx, model.Provider)
	if err != nil {
		return AuthResolution{}, credentialStoreFailure(model.Provider, err)
	}
	auth, hasAuth := r.providerAuth(model.Provider)
	if ok {
		resolution, resolved, err := r.resolveStored(ctx, model, opts, auth, hasAuth, stored)
		if err != nil {
			return AuthResolution{}, err
		}
		if resolved {
			return normalizeAuthResolution(resolution), nil
		}
		return AuthResolution{}, storedCredentialUnsupported(model, stored.Type)
	}

	return r.resolveFallbackResolution(ctx, model, opts, "credential-store:"+string(model.Provider))
}

func (r StoredCredentialAuthResolver) resolveStored(
	ctx context.Context,
	model Model,
	opts Options,
	auth ProviderAuth,
	hasAuth bool,
	stored StoredCredential,
) (AuthResolution, bool, error) {
	switch stored.Type {
	case CredentialTypeAPIKey, "":
		apiKey := auth.APIKey
		if apiKey == nil {
			apiKey = EnvironmentAPIKeyAuth("")
		}
		return resolveAPIKeyAuth(ctx, model, opts, *apiKey, stored, true)
	case CredentialTypeOAuthToken:
		if !hasAuth || auth.OAuth == nil {
			return AuthResolution{}, false, nil
		}
		resolution, err := r.resolveStoredOAuth(ctx, model, opts, *auth.OAuth, stored)
		if err != nil {
			return AuthResolution{}, false, err
		}
		return resolution, true, nil
	default:
		return AuthResolution{}, false, nil
	}
}

func (r StoredCredentialAuthResolver) resolveStoredOAuth(
	ctx context.Context,
	model Model,
	opts Options,
	oauth OAuthAuth,
	stored StoredCredential,
) (AuthResolution, error) {
	credential := stored
	refreshBefore := oauth.RefreshBefore
	if refreshBefore == 0 {
		refreshBefore = defaultOAuthRefreshBefore
	}
	now := r.Now
	if now == nil {
		now = time.Now
	}
	if oauthvalidity.NeedsRefresh(now(), credential.Expiry, refreshBefore, opts.OAuthMinimumValidity) {
		if oauth.Refresh == nil {
			return AuthResolution{}, storedCredentialUnsupported(model, CredentialTypeOAuthToken)
		}
		post, err := r.refreshedStoredOAuth(ctx, model, oauth, credential, now, refreshBefore, opts.OAuthMinimumValidity)
		if err != nil {
			return AuthResolution{}, err
		}
		credential = post
		// The default window only triggers a refresh; an explicit minimum is a
		// requirement the refreshed token must meet.
		if opts.OAuthMinimumValidity != nil && oauthvalidity.NeedsRefresh(now(), credential.Expiry, refreshBefore, opts.OAuthMinimumValidity) {
			return AuthResolution{}, &storedOAuthError{fmt.Errorf("provider oauth: refresh %s returned a token that expires too soon for the requested minimum validity: %w", model.Provider, ErrCredentialUnavailable)}
		}
	}
	if oauth.Credential == nil {
		return AuthResolution{}, storedCredentialUnsupported(model, CredentialTypeOAuthToken)
	}
	resolved, err := oauth.Credential(ctx, model, opts, credential)
	if err != nil {
		return AuthResolution{}, &storedOAuthError{err}
	}
	if resolved.Source == "" {
		resolved.Source = "credential-store:" + string(model.Provider)
	}
	resolution := AuthResolution{Credential: resolved, Source: resolved.Source}
	if oauth.BaseURL != nil {
		resolution.BaseURL = oauth.BaseURL(model, credential)
	}
	return resolution, nil
}

// refreshedStoredOAuth refreshes observed and returns the stored credential
// afterwards: the refreshed one, or the one another request stored first.
func (r StoredCredentialAuthResolver) refreshedStoredOAuth(
	ctx context.Context,
	model Model,
	oauth OAuthAuth,
	observed StoredCredential,
	now func() time.Time,
	refreshBefore time.Duration,
	minimumValidity *time.Duration,
) (StoredCredential, error) {
	post, ok, err := r.refreshStoredOAuth(ctx, model.Provider, oauth, observed, now, refreshBefore, minimumValidity)
	if err != nil {
		return StoredCredential{}, &storedOAuthError{fmt.Errorf("provider oauth: refresh %s: %w", model.Provider, err)}
	}
	if !ok {
		// The refresh found the credential changed by another request and
		// left it alone; a store may report nothing then, so read what it now
		// holds.
		post, ok, err = r.Store.ReadCredential(ctx, model.Provider)
		if err != nil {
			return StoredCredential{}, &storedOAuthError{credentialStoreFailure(model.Provider, err)}
		}
	}
	// The stored OAuth credential owned the provider when this request began;
	// if it was removed meanwhile, an environment key must not silently take
	// its place.
	if !ok || post.Type != CredentialTypeOAuthToken {
		return StoredCredential{}, &storedOAuthError{unavailableCredential(model, "credential-store:"+string(model.Provider))}
	}
	return post, nil
}

func (r StoredCredentialAuthResolver) refreshStoredOAuth(
	ctx context.Context,
	provider ProviderID,
	oauth OAuthAuth,
	observed StoredCredential,
	now func() time.Time,
	refreshBefore time.Duration,
	minimumValidity *time.Duration,
) (StoredCredential, bool, error) {
	credential, ok, err := r.Store.ModifyCredential(ctx, provider, func(current StoredCredential, currentOK bool) (StoredCredential, bool, error) {
		if !currentOK || current.Type != CredentialTypeOAuthToken {
			return StoredCredential{}, false, nil
		}
		if !sameOAuthCredential(current, observed) {
			return StoredCredential{}, false, nil
		}
		if !oauthvalidity.NeedsRefresh(now(), current.Expiry, refreshBefore, minimumValidity) {
			return StoredCredential{}, false, nil
		}
		if err := ctx.Err(); err != nil {
			return StoredCredential{}, false, err
		}
		refreshCtx, cancel := oauthvalidity.RefreshContext(ctx)
		defer cancel()
		refreshed, err := oauth.Refresh(refreshCtx, current)
		if err != nil {
			return StoredCredential{}, false, err
		}
		refreshed.Type = CredentialTypeOAuthToken
		return refreshed, true, nil
	})
	if err != nil {
		return StoredCredential{}, false, credentialStoreFailure(provider, err)
	}
	return credential, ok, nil
}

func sameOAuthCredential(left StoredCredential, right StoredCredential) bool {
	return left.Type == right.Type &&
		left.Value == right.Value &&
		left.RefreshToken == right.RefreshToken &&
		left.Expiry.Equal(right.Expiry)
}

func (r StoredCredentialAuthResolver) resolveFallbackResolution(ctx context.Context, model Model, opts Options, source string) (AuthResolution, error) {
	if r.Fallback == nil {
		return AuthResolution{}, unavailableCredential(model, source)
	}
	resolution, err := resolveAuthResolution(ctx, model, opts, r.Fallback)
	if err == nil {
		return resolution, nil
	}
	if errors.Is(err, ErrCredentialUnavailable) {
		sources := append([]string{source}, credentialErrorSources(err)...)
		return AuthResolution{}, unavailableCredential(model, sources...)
	}
	return AuthResolution{}, err
}

func (r StoredCredentialAuthResolver) providerAuth(provider ProviderID) (ProviderAuth, bool) {
	// The default registry is read directly: DefaultRegistry copies the
	// whole catalog, which would cost every request.
	registry := r.Registry
	if registry == nil {
		registry = defaultRegistry
	}
	return registry.ProviderAuth(provider)
}

// ResolveProviderAuth resolves auth using a descriptor and optional store.
func ResolveProviderAuth(ctx context.Context, model Model, opts Options, auth ProviderAuth, store CredentialStore) (AuthResolution, bool, error) {
	var stored StoredCredential
	var storedOK bool
	var err error
	if store != nil {
		stored, storedOK, err = store.ReadCredential(ctx, model.Provider)
		if err != nil {
			return AuthResolution{}, false, credentialStoreFailure(model.Provider, err)
		}
	}
	if storedOK {
		switch stored.Type {
		case CredentialTypeAPIKey, "":
			if auth.APIKey == nil {
				return AuthResolution{}, false, storedCredentialUnsupported(model, stored.Type)
			}
			return resolveAPIKeyAuth(ctx, model, opts, *auth.APIKey, stored, true)
		case CredentialTypeOAuthToken:
			resolver := StoredCredentialAuthResolver{Store: store, Registry: NewRegistry()}
			resolution, err := resolver.resolveStoredOAuth(ctx, model, opts, valueOrDefaultOAuth(auth.OAuth), stored)
			if err != nil {
				return AuthResolution{}, false, err
			}
			return resolution, true, nil
		default:
			return AuthResolution{}, false, storedCredentialUnsupported(model, stored.Type)
		}
	}
	if auth.APIKey == nil {
		return AuthResolution{}, false, nil
	}
	return resolveAPIKeyAuth(ctx, model, opts, *auth.APIKey, StoredCredential{}, false)
}

func resolveAPIKeyAuth(ctx context.Context, model Model, opts Options, auth APIKeyAuth, stored StoredCredential, storedOK bool) (AuthResolution, bool, error) {
	if auth.Resolve == nil {
		auth.Resolve = EnvironmentAPIKeyAuth(auth.Name, auth.EnvVars...).Resolve
	}
	return auth.Resolve(ctx, model, opts, stored, storedOK)
}

func valueOrDefaultOAuth(oauth *OAuthAuth) OAuthAuth {
	if oauth == nil {
		return OAuthAuth{}
	}
	return *oauth
}

// storedOAuthError marks a failure of a stored OAuth credential. The stored
// credential owns its provider, so ChainAuthResolver reports the failure
// instead of falling back to environment credentials. It still matches the
// errors it wraps, such as ErrCredentialUnavailable.
type storedOAuthError struct {
	err error
}

func (e *storedOAuthError) Error() string {
	return e.err.Error()
}

func (e *storedOAuthError) Unwrap() error {
	return e.err
}

func storedCredentialUnsupported(model Model, typ CredentialType) error {
	return &Error{
		Code:     ErrorUnsupported,
		Message:  fmt.Sprintf("stored credential type %q is not supported for provider auth", typ),
		Provider: model.Provider,
		Model:    model.ID,
	}
}

func cloneProviderAuth(auth ProviderAuth) ProviderAuth {
	if auth.APIKey != nil {
		apiKey := *auth.APIKey
		apiKey.EnvVars = append([]string(nil), auth.APIKey.EnvVars...)
		auth.APIKey = &apiKey
	}
	if auth.OAuth != nil {
		oauth := *auth.OAuth
		auth.OAuth = &oauth
	}
	return auth
}

func registerBuiltinProviderAuths(registry *Registry) {
	for provider := range defaultProviderEnvNames {
		_ = registry.RegisterProviderAuth(provider, ProviderAuth{
			APIKey: EnvironmentAPIKeyAuth(defaultProviderAuthName(provider)),
		})
	}
}

func defaultProviderAuthName(provider ProviderID) string {
	if provider == "" {
		return "API key"
	}
	return string(provider) + " API key"
}
