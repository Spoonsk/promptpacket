// Package redaction implements promptreceipts' deterministic capture-time
// redaction engine.
//
// Redaction is the load-bearing safety piece: it runs at capture time, before
// anything is stored, and the raw prompt never leaves memory. It is pure
// deterministic logic: no network access, no confidence thresholds and no
// quarantine. Every match from every tier is redacted; recall over precision.
// Over-redacting commit SHAs, UUIDs, public certificates or other opaque
// strings is an accepted loss.
//
// Callers store only Result.Text. If Redact returns an error (an internal
// failure; input is never returned on error), the caller must not store the
// raw input: warn loudly and attach nothing rather than storing raw
// (docs/architecture.md §2). Redaction is deterministic and idempotent via a
// bounded internal fixpoint; see redact.go for the recall-first contract.
package redaction

import (
	"sort"
	"strconv"
	"strings"
)

// Type is a placeholder type label from the controlled vocabulary. A
// placeholder is rendered as "[REDACTED:<type>]".
type Type string

// Placeholder types emitted by the engine. Types are lowercase kebab-case
// labels; the generic fallback for opaque strings that no specific format or
// keyword identifies is [REDACTED:secret].
const (
	TypeAPIKey           Type = "api-key"
	TypePassword         Type = "password"
	TypeSecret           Type = "secret"
	TypeToken            Type = "token"
	TypeBearerToken      Type = "bearer-token"
	TypeBasicAuth        Type = "basic-auth"
	TypeJWT              Type = "jwt"
	TypeConnectionString Type = "connection-string"
	TypeCredentialedURL  Type = "credentialed-url"
	TypeCredential       Type = "credential"
	TypePrivateKey       Type = "private-key"
	TypeUsername         Type = "username"
	TypeHostname         Type = "hostname"
	TypeIPAddress        Type = "ip-address"
)

// genericType is the placeholder type for opaque strings that no specific
// format or context keyword identifies.
const genericType = TypeSecret

var knownTypes = []Type{
	TypeAPIKey,
	TypePassword,
	TypeSecret,
	TypeToken,
	TypeBearerToken,
	TypeBasicAuth,
	TypeJWT,
	TypeConnectionString,
	TypeCredentialedURL,
	TypeCredential,
	TypePrivateKey,
	TypeUsername,
	TypeHostname,
	TypeIPAddress,
}

// IsKnownType reports whether t is part of the controlled placeholder
// vocabulary.
func IsKnownType(t string) bool {
	for _, k := range knownTypes {
		if string(k) == t {
			return true
		}
	}
	return false
}

// KnownTypes returns the controlled placeholder vocabulary in deterministic
// order. Callers must not mutate the returned slice.
func KnownTypes() []Type {
	out := make([]Type, len(knownTypes))
	copy(out, knownTypes)
	return out
}

// Placeholder renders the placeholder text for a placeholder type.
func Placeholder(t Type) string {
	return "[REDACTED:" + string(t) + "]"
}

// Result is the redacted text plus metadata about what was redacted. Counts is
// always non-nil and records placeholder types and counts only — never
// values, prompts or positions.
type Result struct {
	Text   string
	Counts map[Type]int
}

// Total returns the number of placeholders inserted.
func (r Result) Total() int {
	total := 0
	for _, n := range r.Counts {
		total += n
	}
	return total
}

// Types returns the distinct placeholder types in sorted order.
func (r Result) Types() []Type {
	types := make([]Type, 0, len(r.Counts))
	for t := range r.Counts {
		types = append(types, t)
	}
	sort.Slice(types, func(i, j int) bool { return types[i] < types[j] })
	return types
}

// Summary renders a deterministic, value-free description of the redactions,
// e.g. "api-key=1, password=2". It is intended for banners and audit logs and
// never includes prompt text.
func (r Result) Summary() string {
	types := r.Types()
	if len(types) == 0 {
		return ""
	}
	parts := make([]string, 0, len(types))
	for _, t := range types {
		parts = append(parts, string(t)+"="+strconv.Itoa(r.Counts[t]))
	}
	return strings.Join(parts, ", ")
}
