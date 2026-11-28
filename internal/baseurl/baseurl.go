// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

// Package baseurl resolves the base URL of a provider request.
package baseurl

import "strings"

// Sources are the places a request's base URL can come from, in precedence
// order.
type Sources struct {
	// Request is the request's base_url provider option.
	Request string
	// Model is a custom model's own base URL.
	Model string
	// Configured is the provider's base URL set with WithBaseURL.
	Configured string
	// Catalog is the base URL in built-in model metadata.
	Catalog string
	// Fallback is the provider's default base URL.
	Fallback string
}

// Resolve returns the first non-blank source, without a trailing slash.
func Resolve(sources Sources) string {
	for _, value := range []string{sources.Request, sources.Model, sources.Configured, sources.Catalog, sources.Fallback} {
		if value = strings.TrimSpace(value); value != "" {
			return strings.TrimRight(value, "/")
		}
	}
	return ""
}
