// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package sigma

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/wintermi/sigma/internal/redact"
)

// StoredCredential is provider-owned authentication material read from a
// caller-supplied CredentialStore.
type StoredCredential struct {
	Type         CredentialType
	Value        string
	RefreshToken string
	Expiry       time.Time
	Source       string
	ProviderEnv  map[string]string
	Metadata     map[string]any
}

// String returns a redacted credential description.
func (c StoredCredential) String() string {
	return redact.Credential("stored credential type="+string(c.Type), c.Expiry, "value", c.Value, "refresh_token", c.RefreshToken)
}

// Format prevents fmt from printing secrets with struct formatting verbs.
func (c StoredCredential) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, c.String())
}

// CredentialModifyFunc receives the current stored credential. Return ok=false
// to leave the existing credential unchanged.
type CredentialModifyFunc func(current StoredCredential, ok bool) (next StoredCredential, nextOK bool, err error)

// CredentialStore stores one credential per provider.
//
// ModifyCredential returns the credential stored once modify returns: the one
// modify wrote, or, when modify returns ok=false, the current credential left
// unchanged, with ok=false only when nothing is stored.
//
// ModifyCredential's context bounds only the wait for the provider's lock and
// the reads before modify is called. Once modify returns a credential to
// store, the write must complete even if the context is canceled: sigma
// refreshes OAuth tokens inside modify, and a provider that rotates refresh
// tokens has already invalidated the stored one, so dropping the write would
// force a new login.
type CredentialStore interface {
	ReadCredential(context.Context, ProviderID) (StoredCredential, bool, error)
	ModifyCredential(context.Context, ProviderID, CredentialModifyFunc) (StoredCredential, bool, error)
	DeleteCredential(context.Context, ProviderID) error
}

// InMemoryCredentialStore is a process-local CredentialStore implementation.
type InMemoryCredentialStore struct {
	mu          sync.Mutex
	credentials map[ProviderID]StoredCredential
	locks       map[ProviderID]chan struct{}
}

// NewInMemoryCredentialStore constructs an empty in-memory credential store.
func NewInMemoryCredentialStore() *InMemoryCredentialStore {
	return &InMemoryCredentialStore{
		credentials: make(map[ProviderID]StoredCredential),
		locks:       make(map[ProviderID]chan struct{}),
	}
}

// ReadCredential returns a copied credential for provider.
func (s *InMemoryCredentialStore) ReadCredential(_ context.Context, provider ProviderID) (StoredCredential, bool, error) {
	if provider == "" {
		return StoredCredential{}, false, credentialStoreError("provider id is required")
	}
	s.ensure()
	s.mu.Lock()
	defer s.mu.Unlock()

	credential, ok := s.credentials[provider]
	return cloneStoredCredential(credential), ok, nil
}

// ModifyCredential serializes read-modify-write operations for one provider.
func (s *InMemoryCredentialStore) ModifyCredential(ctx context.Context, provider ProviderID, fn CredentialModifyFunc) (StoredCredential, bool, error) {
	if provider == "" {
		return StoredCredential{}, false, credentialStoreError("provider id is required")
	}
	if fn == nil {
		return StoredCredential{}, false, credentialStoreError("credential modify function is required")
	}
	s.ensure()
	lock, err := s.providerLock(ctx, provider)
	if err != nil {
		return StoredCredential{}, false, err
	}
	defer func() { <-lock }()

	s.mu.Lock()
	current, ok := s.credentials[provider]
	s.mu.Unlock()

	next, nextOK, err := fn(cloneStoredCredential(current), ok)
	if err != nil {
		return StoredCredential{}, false, err
	}
	if !nextOK {
		return cloneStoredCredential(current), ok, nil
	}

	copied := cloneStoredCredential(next)
	s.mu.Lock()
	s.credentials[provider] = copied
	s.mu.Unlock()
	return cloneStoredCredential(copied), true, nil
}

// DeleteCredential removes a provider credential.
func (s *InMemoryCredentialStore) DeleteCredential(ctx context.Context, provider ProviderID) error {
	if provider == "" {
		return credentialStoreError("provider id is required")
	}
	s.ensure()
	lock, err := s.providerLock(ctx, provider)
	if err != nil {
		return err
	}
	defer func() { <-lock }()

	s.mu.Lock()
	delete(s.credentials, provider)
	s.mu.Unlock()
	return nil
}

func (s *InMemoryCredentialStore) ensure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.credentials == nil {
		s.credentials = make(map[ProviderID]StoredCredential)
	}
	if s.locks == nil {
		s.locks = make(map[ProviderID]chan struct{})
	}
}

// providerLock acquires ownership without making canceled callers wait for a refresh.
func (s *InMemoryCredentialStore) providerLock(ctx context.Context, provider ProviderID) (chan struct{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	lock := s.locks[provider]
	if lock == nil {
		lock = make(chan struct{}, 1)
		s.locks[provider] = lock
	}
	s.mu.Unlock()

	select {
	case lock <- struct{}{}:
		// Both ownership and cancellation may become ready together.
		if err := ctx.Err(); err != nil {
			<-lock
			return nil, err
		}
		return lock, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func cloneStoredCredential(credential StoredCredential) StoredCredential {
	credential.ProviderEnv = copyStringStringMap(credential.ProviderEnv)
	credential.Metadata = copyStringAnyMap(credential.Metadata)
	return credential
}

func credentialStoreError(message string) error {
	return &Error{Code: ErrorInvalidOptions, Message: "credential store: " + message}
}

func credentialStoreFailure(provider ProviderID, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("credential store: %s: %w", provider, err)
}
