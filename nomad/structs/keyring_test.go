// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package structs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"fmt"
	"testing"

	"github.com/hashicorp/nomad/ci"
	"github.com/shoenig/test/must"
)

func TestKEKProviderConfig_Validate(t *testing.T) {
	ci.Parallel(t)

	testCases := []struct {
		name                  string
		inputKeyringConfig    *KEKProviderConfig
		expectedErrorContains string
	}{
		{
			name:                  "nil",
			inputKeyringConfig:    nil,
			expectedErrorContains: "",
		},
		{
			name: "aead",
			inputKeyringConfig: &KEKProviderConfig{
				Provider: "aead",
			},
			expectedErrorContains: "",
		},
		{
			name: "awskms",
			inputKeyringConfig: &KEKProviderConfig{
				Provider: "awskms",
			},
			expectedErrorContains: "",
		},
		{
			name: "azurekeyvault",
			inputKeyringConfig: &KEKProviderConfig{
				Provider: "azurekeyvault",
			},
			expectedErrorContains: "",
		},
		{
			name: "gcpckms",
			inputKeyringConfig: &KEKProviderConfig{
				Provider: "gcpckms",
			},
			expectedErrorContains: "",
		},
		{
			name: "transit",
			inputKeyringConfig: &KEKProviderConfig{
				Provider: "transit",
			},
			expectedErrorContains: "",
		},
		{
			name: "unknown",
			inputKeyringConfig: &KEKProviderConfig{
				Provider: "unknown",
			},
			expectedErrorContains: "unknown keyring provider",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			actualError := tc.inputKeyringConfig.Validate()
			if tc.expectedErrorContains == "" {
				must.NoError(t, actualError)
			} else {
				must.ErrorContains(t, actualError, tc.expectedErrorContains)
			}
		})
	}
}

func TestKeyring_OIDCDiscoveryConfig(t *testing.T) {
	ci.Parallel(t)

	c, err := NewOIDCDiscoveryConfig("")
	must.Error(t, err)
	must.Nil(t, c)

	c, err = NewOIDCDiscoveryConfig(":/invalid")
	must.Error(t, err)
	must.Nil(t, c)

	const testIssuer = "https://oidc.test.nomadproject.io/"
	c, err = NewOIDCDiscoveryConfig(testIssuer)
	must.NoError(t, err)
	must.NotNil(t, c)
	must.Eq(t, testIssuer, c.Issuer)
	must.StrHasPrefix(t, testIssuer, c.JWKS)
	must.SliceNotEmpty(t, c.IDTokenAlgs)
	must.SliceNotEmpty(t, c.ResponseTypes)
	must.SliceNotEmpty(t, c.Subjects)
}

func TestKeyring_OIDCDiscoveryConfig_WithAlgorithms(t *testing.T) {
	ci.Parallel(t)

	c, err := NewOIDCDiscoveryConfig("https://oidc.test.nomadproject.io/")
	must.NoError(t, err)
	must.Eq(t, []string{PubKeyAlgRS256, PubKeyAlgEdDSA}, c.IDTokenAlgs)

	out := c.WithAlgorithms(PubKeyAlgES384, "", PubKeyAlgRS256, PubKeyAlgES384, PubKeyAlgES512)
	must.Eq(t, []string{PubKeyAlgRS256, PubKeyAlgEdDSA, PubKeyAlgES384, PubKeyAlgES512}, out.IDTokenAlgs)
	must.Eq(t, c.Issuer, out.Issuer)
	must.Eq(t, c.JWKS, out.JWKS)

	// The original is not modified.
	must.Eq(t, []string{PubKeyAlgRS256, PubKeyAlgEdDSA}, c.IDTokenAlgs)

	must.Nil(t, (*OIDCDiscoveryConfig)(nil).WithAlgorithms(PubKeyAlgES384))
}

func TestIdentitySigningConfig_Validate(t *testing.T) {
	ci.Parallel(t)

	testCases := []struct {
		name        string
		input       *IdentitySigningConfig
		expectedErr string
	}{
		{name: "nil", input: nil},
		{name: "default", input: DefaultIdentitySigningConfig()},
		{name: "rs256 2048", input: &IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 2048}},
		{name: "rs256 3072", input: &IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 3072}},
		{name: "rs256 4096", input: &IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 4096}},
		{name: "es384", input: &IdentitySigningConfig{Algorithm: PubKeyAlgES384}},
		{name: "es512", input: &IdentitySigningConfig{Algorithm: PubKeyAlgES512}},
		{
			name:        "empty algorithm",
			input:       &IdentitySigningConfig{},
			expectedErr: `algorithm "" is not supported`,
		},
		{
			name:        "eddsa not selectable",
			input:       &IdentitySigningConfig{Algorithm: PubKeyAlgEdDSA},
			expectedErr: `algorithm "EdDSA" is not supported`,
		},
		{
			name:        "lowercase algorithm",
			input:       &IdentitySigningConfig{Algorithm: "es384"},
			expectedErr: `algorithm "es384" is not supported`,
		},
		{
			name:        "rsa key size too small",
			input:       &IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 1024},
			expectedErr: "rsa_key_size must be at least 2048 bits",
		},
		{
			name:        "rsa key size unsupported",
			input:       &IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 2049},
			expectedErr: "rsa_key_size 2049 is not supported",
		},
		{
			name:        "rsa key size with ecdsa",
			input:       &IdentitySigningConfig{Algorithm: PubKeyAlgES512, RSAKeySize: 4096},
			expectedErr: "rsa_key_size can only be set when algorithm is",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.input.Validate()
			if tc.expectedErr == "" {
				must.NoError(t, err)
			} else {
				must.ErrorContains(t, err, tc.expectedErr)
			}
		})
	}
}

func TestNewUnwrappedRootKeyWithSigning(t *testing.T) {
	ci.Parallel(t)

	t.Run("default", func(t *testing.T) {
		key, err := NewUnwrappedRootKey(EncryptionAlgorithmAES256GCM)
		must.NoError(t, err)
		must.Len(t, 32, key.Key)
		must.SliceEmpty(t, key.ECDSAKey)

		rsaKey, err := x509.ParsePKCS1PrivateKey(key.RSAKey)
		must.NoError(t, err)
		must.Eq(t, 2048, rsaKey.N.BitLen())
	})

	for _, bits := range []int{2048, 3072, 4096} {
		t.Run(fmt.Sprintf("rsa-%d", bits), func(t *testing.T) {
			key, err := NewUnwrappedRootKeyWithSigning(EncryptionAlgorithmAES256GCM,
				&IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: bits})
			must.NoError(t, err)
			must.SliceEmpty(t, key.ECDSAKey)

			rsaKey, err := x509.ParsePKCS1PrivateKey(key.RSAKey)
			must.NoError(t, err)
			must.Eq(t, bits, rsaKey.N.BitLen())
		})
	}

	for alg, curve := range map[string]elliptic.Curve{
		PubKeyAlgES384: elliptic.P384(),
		PubKeyAlgES512: elliptic.P521(),
	} {
		t.Run(alg, func(t *testing.T) {
			key, err := NewUnwrappedRootKeyWithSigning(EncryptionAlgorithmAES256GCM,
				&IdentitySigningConfig{Algorithm: alg})
			must.NoError(t, err)
			must.Len(t, 32, key.Key)
			must.SliceEmpty(t, key.RSAKey)

			ecdsaKey, err := x509.ParseECPrivateKey(key.ECDSAKey)
			must.NoError(t, err)
			must.Eq(t, curve, ecdsaKey.Curve)

			curveAlg, err := ECDSACurveAlgorithm(ecdsaKey.Curve)
			must.NoError(t, err)
			must.Eq(t, alg, curveAlg)

			// The key material survives copies and state changes.
			must.Eq(t, key.ECDSAKey, key.Copy().ECDSAKey)
			must.Eq(t, key.ECDSAKey, key.MakeActive().ECDSAKey)
			must.Eq(t, key.ECDSAKey, key.MakeInactive().ECDSAKey)
		})
	}

	t.Run("invalid", func(t *testing.T) {
		_, err := NewUnwrappedRootKeyWithSigning(EncryptionAlgorithmAES256GCM,
			&IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 1024})
		must.ErrorContains(t, err, "rsa_key_size must be at least 2048 bits")
	})
}

func TestKeyringPublicKey_GetPublicKey(t *testing.T) {
	ci.Parallel(t)

	for alg, curve := range map[string]elliptic.Curve{
		PubKeyAlgES384: elliptic.P384(),
		PubKeyAlgES512: elliptic.P521(),
	} {
		t.Run(alg, func(t *testing.T) {
			key, err := NewUnwrappedRootKeyWithSigning(EncryptionAlgorithmAES256GCM,
				&IdentitySigningConfig{Algorithm: alg})
			must.NoError(t, err)
			privKey, err := x509.ParseECPrivateKey(key.ECDSAKey)
			must.NoError(t, err)
			der, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
			must.NoError(t, err)

			pubKey := &KeyringPublicKey{Algorithm: alg, PublicKey: der}
			typed, err := pubKey.GetPublicKey()
			must.NoError(t, err)
			ecdsaPubKey, ok := typed.(*ecdsa.PublicKey)
			must.True(t, ok)
			must.Eq(t, curve, ecdsaPubKey.Curve)
			must.True(t, privKey.PublicKey.Equal(ecdsaPubKey))
		})
	}

	t.Run("curve does not match algorithm", func(t *testing.T) {
		key, err := NewUnwrappedRootKeyWithSigning(EncryptionAlgorithmAES256GCM,
			&IdentitySigningConfig{Algorithm: PubKeyAlgES384})
		must.NoError(t, err)
		privKey, err := x509.ParseECPrivateKey(key.ECDSAKey)
		must.NoError(t, err)
		der, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
		must.NoError(t, err)

		pubKey := &KeyringPublicKey{Algorithm: PubKeyAlgES512, PublicKey: der}
		_, err = pubKey.GetPublicKey()
		must.ErrorContains(t, err, "does not match algorithm")
	})

	t.Run("rsa key with ecdsa algorithm", func(t *testing.T) {
		key, err := NewUnwrappedRootKey(EncryptionAlgorithmAES256GCM)
		must.NoError(t, err)
		privKey, err := x509.ParsePKCS1PrivateKey(key.RSAKey)
		must.NoError(t, err)
		der, err := x509.MarshalPKIXPublicKey(&privKey.PublicKey)
		must.NoError(t, err)

		pubKey := &KeyringPublicKey{Algorithm: PubKeyAlgES384, PublicKey: der}
		_, err = pubKey.GetPublicKey()
		must.ErrorContains(t, err, "unexpected key type")
	})

	t.Run("rs256", func(t *testing.T) {
		key, err := NewUnwrappedRootKeyWithSigning(EncryptionAlgorithmAES256GCM,
			&IdentitySigningConfig{Algorithm: PubKeyAlgRS256, RSAKeySize: 4096})
		must.NoError(t, err)
		privKey, err := x509.ParsePKCS1PrivateKey(key.RSAKey)
		must.NoError(t, err)

		pubKey := &KeyringPublicKey{
			Algorithm: PubKeyAlgRS256,
			PublicKey: x509.MarshalPKCS1PublicKey(&privKey.PublicKey),
		}
		typed, err := pubKey.GetPublicKey()
		must.NoError(t, err)
		rsaPubKey, ok := typed.(*rsa.PublicKey)
		must.True(t, ok)
		must.Eq(t, 4096, rsaPubKey.N.BitLen())
	})
}

func TestECDSACurveAlgorithm(t *testing.T) {
	ci.Parallel(t)

	_, err := ECDSACurveAlgorithm(elliptic.P256())
	must.ErrorContains(t, err, "unsupported ecdsa curve")

	_, err = ECDSACurveAlgorithm(nil)
	must.ErrorContains(t, err, "unsupported ecdsa curve")
}
