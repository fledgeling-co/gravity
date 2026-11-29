// Package agyauth builds the identity and credentials Gravity uses to present as
// the Antigravity CLI to Google's Cloud Code Assist endpoint (PRD §8.4), the way
// Perch's Relay does [P1-P6]. Nothing here is baked into the binary: the version
// and changelist and the OAuth client credentials are read at runtime from the
// user's own installed `agy` (AUTH-3, AUTH-6), so a Gravity release carries no
// Google credential (§8.5).
//
// This package builds requests and credentials; it performs no live call. The
// live transport (the subscription backend) and token storage live elsewhere.
package agyauth

import (
	"fmt"
	"runtime"
)

// AuthMethod is one of `agy`'s own account-tier classification strings (AUTH-4).
// It is a classification, never a token.
type AuthMethod string

const (
	Business     AuthMethod = "business"
	Consumer     AuthMethod = "consumer"
	Paygo        AuthMethod = "paygo"
	StandardTier AuthMethod = "standard-tier"
	FreeTier     AuthMethod = "free-tier"
)

// DefaultAuthMethod is used when the tier is unknown; `business` dominates in the
// binary's own strings [P2].
const DefaultAuthMethod = Business

// Valid reports whether m is one of the known classifications.
func (m AuthMethod) Valid() bool {
	switch m {
	case Business, Consumer, Paygo, StandardTier, FreeTier:
		return true
	}
	return false
}

// Identity is the Antigravity CLI identity Gravity declares (AUTH-2).
type Identity struct {
	Version    string // from `agy --version` (AUTH-3)
	Changelist string // Blaze stamp from the agy binary (AUTH-3)
	OSType     string // Go GOOS
	Arch       string // Go GOARCH
	AuthMethod AuthMethod
}

// NewIdentity builds an identity, filling os_type and arch from the Go runtime —
// the values the endpoint's own Go client sends (AUTH-2).
func NewIdentity(version, changelist string, method AuthMethod) Identity {
	if !method.Valid() {
		method = DefaultAuthMethod
	}
	return Identity{
		Version:    version,
		Changelist: changelist,
		OSType:     runtime.GOOS,
		Arch:       runtime.GOARCH,
		AuthMethod: method,
	}
}

// UserAgent renders the AUTH-2 product string. Authorization is set separately,
// last, by the transport so nothing can overwrite it [P2].
func (i Identity) UserAgent() string {
	return fmt.Sprintf("antigravity/cli/%s (aidev_client; os_type=%s; arch=%s; cl=%s; auth_method=%s)",
		i.Version, i.OSType, i.Arch, i.Changelist, i.AuthMethod)
}

// Complete reports whether the identity has the fields the endpoint gates on
// (AUTH-1/3): a version and a changelist both read from the binary.
func (i Identity) Complete() bool {
	return i.Version != "" && i.Changelist != "" && i.OSType != "" && i.Arch != ""
}
