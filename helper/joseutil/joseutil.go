// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package joseutil

import (
	"errors"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

var ErrNoKeyID = errors.New("missing key ID header")

// SignatureAlgorithms is the set of algorithms Nomad uses to sign identity
// JWTs. It must be passed when parsing a signed JWT so that tokens using any
// other algorithm, including "none", are rejected.
var SignatureAlgorithms = []jose.SignatureAlgorithm{jose.RS256, jose.EdDSA}

// KeyID returns the KeyID header for a JWT or ErrNoKeyID if a key id could not
// be found. No clue why jose makes this so awkward.
func KeyID(token *jwt.JSONWebToken) (string, error) {
	for _, h := range token.Headers {
		if h.KeyID != "" {
			return h.KeyID, nil
		}
	}
	return "", ErrNoKeyID
}
