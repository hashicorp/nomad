// Copyright IBM Corp. 2015, 2026
// SPDX-License-Identifier: BUSL-1.1

package structs

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/golang/protobuf/proto"
	wrapping "github.com/hashicorp/go-kms-wrapping/v2"
	"github.com/hashicorp/nomad/helper"
	"github.com/hashicorp/nomad/helper/crypto"
	"github.com/hashicorp/nomad/helper/uuid"
)

const (
	// PubKeyAlgEdDSA is the JWA (JSON Web Algorithm) for ed25519 public keys
	// used for signatures.
	//
	// Only root keys created before Nomad 1.7 sign with EdDSA. Signing
	// workload identities with these keys is deprecated: rotate them out. They
	// are still supported and no removal version has been set.
	PubKeyAlgEdDSA = string(jose.EdDSA)

	// PubKeyAlgRS256 is the JWA for RSA public keys used for signatures with
	// SHA-256. Support is required by AWS OIDC IAM Provider.
	//
	// RS256 is the default workload identity signing algorithm. Its use for
	// workload identity signing is deprecated in favor of RS384, RS512, ES384
	// or ES512, because guidance such as CNSA requires SHA-384 or stronger.
	// It remains the default and is still supported, and no removal version
	// has been set.
	PubKeyAlgRS256 = string(jose.RS256)

	// PubKeyAlgRS384 is the JWA for RSA public keys used for signatures with
	// SHA-384.
	PubKeyAlgRS384 = string(jose.RS384)

	// PubKeyAlgRS512 is the JWA for RSA public keys used for signatures with
	// SHA-512.
	PubKeyAlgRS512 = string(jose.RS512)

	// PubKeyAlgES384 is the JWA for ECDSA P-384 public keys used for
	// signatures.
	PubKeyAlgES384 = string(jose.ES384)

	// PubKeyAlgES512 is the JWA for ECDSA P-521 public keys used for
	// signatures.
	PubKeyAlgES512 = string(jose.ES512)

	// PubKeyUseSig is the JWK (JSON Web Key) "use" parameter value for
	// signatures.
	PubKeyUseSig = "sig"

	// JWKSPath is the path component of the URL to Nomad's JWKS endpoint.
	JWKSPath = "/.well-known/jwks.json"
)

// UnwrappedRootKey is used to encrypt and decrypt variables. This is the
// unencrypted key material and it is never stored in raft.
type UnwrappedRootKey struct {
	Meta *RootKeyMeta
	Key  []byte // serialized to keystore as base64 blob

	// RSAKey is the private key used to sign workload identity JWTs with the
	// RS256, RS384 or RS512 algorithm, as recorded in SigningAlgorithm. It is
	// stored in its PKCS #1, ASN.1 DER form. See x509.MarshalPKCS1PrivateKey
	// for details.
	RSAKey []byte

	// ECDSAKey is the private key used to sign workload identity JWTs with the
	// ES384 or ES512 algorithm, depending on its curve. It is stored in its
	// SEC 1, ASN.1 DER form. See x509.MarshalECPrivateKey for details. When
	// set, it takes precedence over RSAKey. Root keys created by Nomad only
	// ever have one of RSAKey or ECDSAKey set.
	ECDSAKey []byte

	// SigningAlgorithm is the JWA algorithm that this root key signs workload
	// identity JWTs with. An RSA key can sign with RS256, RS384 or RS512, so
	// the algorithm cannot be inferred from the key material and is recorded
	// with every new root key. Root keys created before this field existed
	// leave it empty: they sign with RS256 if they have an RSAKey and with
	// EdDSA otherwise.
	SigningAlgorithm string
}

// NewUnwrappedRootKey returns a new root key and its metadata. The workload
// identity signing key uses the default RS256 algorithm and RSA key size.
func NewUnwrappedRootKey(algorithm EncryptionAlgorithm) (*UnwrappedRootKey, error) {
	return NewUnwrappedRootKeyWithSigning(algorithm, nil)
}

// NewUnwrappedRootKeyWithSigning returns a new root key and its metadata. The
// workload identity signing key is generated according to the signing config,
// or the default RS256 configuration if it is nil.
func NewUnwrappedRootKeyWithSigning(algorithm EncryptionAlgorithm, signing *IdentitySigningConfig) (*UnwrappedRootKey, error) {
	if signing == nil {
		signing = DefaultIdentitySigningConfig()
	}
	if err := signing.Validate(); err != nil {
		return nil, err
	}

	meta := NewRootKeyMeta()
	meta.Algorithm = algorithm

	rootKey := &UnwrappedRootKey{
		Meta: meta,
	}

	switch algorithm {
	case EncryptionAlgorithmAES256GCM:
		key, err := crypto.Bytes(32)
		if err != nil {
			return nil, fmt.Errorf("failed to generate root key: %w", err)
		}
		rootKey.Key = key
	}

	// Generate the key for signing workload identity JWTs.
	rootKey.SigningAlgorithm = signing.Algorithm
	switch signing.Algorithm {
	case PubKeyAlgES384, PubKeyAlgES512:
		curve := elliptic.P384()
		if signing.Algorithm == PubKeyAlgES512 {
			curve = elliptic.P521()
		}
		ecdsaPrivateKey, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("failed to generate ecdsa key: %w", err)
		}
		rootKey.ECDSAKey, err = x509.MarshalECPrivateKey(ecdsaPrivateKey)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal ecdsa key: %w", err)
		}

	default:
		rsaPrivateKey, err := rsa.GenerateKey(rand.Reader, signing.EffectiveRSAKeySize())
		if err != nil {
			return nil, fmt.Errorf("failed to generate rsa key: %w", err)
		}
		rootKey.RSAKey = x509.MarshalPKCS1PrivateKey(rsaPrivateKey)
	}

	return rootKey, nil
}

func (k *UnwrappedRootKey) Copy() *UnwrappedRootKey {
	return &UnwrappedRootKey{
		Meta:             k.Meta.Copy(),
		Key:              slices.Clone(k.Key),
		RSAKey:           slices.Clone(k.RSAKey),
		ECDSAKey:         slices.Clone(k.ECDSAKey),
		SigningAlgorithm: k.SigningAlgorithm,
	}
}

// MakeActive returns a copy of the RootKey with the meta state set to active
func (k *UnwrappedRootKey) MakeActive() *UnwrappedRootKey {
	meta := k.Meta.Copy()
	meta.State = RootKeyStateActive
	return &UnwrappedRootKey{
		Meta:             meta,
		Key:              slices.Clone(k.Key),
		RSAKey:           slices.Clone(k.RSAKey),
		ECDSAKey:         slices.Clone(k.ECDSAKey),
		SigningAlgorithm: k.SigningAlgorithm,
	}
}

// MakeInactive returns a copy of the RootKey with the meta state set to
// inactive
func (k *UnwrappedRootKey) MakeInactive() *UnwrappedRootKey {
	meta := k.Meta.Copy()
	meta.State = RootKeyStateInactive
	return &UnwrappedRootKey{
		Meta:             meta,
		Key:              slices.Clone(k.Key),
		RSAKey:           slices.Clone(k.RSAKey),
		ECDSAKey:         slices.Clone(k.ECDSAKey),
		SigningAlgorithm: k.SigningAlgorithm,
	}
}

// RequiresSigningAlgorithmSupport returns true if the root key signs with an
// algorithm other than RS256 (or the EdDSA fallback of root keys created before
// Nomad 1.7). Servers that predate configurable signing algorithms ignore the
// ECDSA key and the recorded algorithm, so they would sign with a different
// algorithm under the same key ID.
func (k *UnwrappedRootKey) RequiresSigningAlgorithmSupport() bool {
	return len(k.ECDSAKey) > 0 ||
		(k.SigningAlgorithm != "" && k.SigningAlgorithm != PubKeyAlgRS256)
}

// RootKey represents the key material encrypted by a set of KMS wrapping
// plugins, plus metadata. It is stored in Raft.
type RootKey struct {
	KeyID       string // UUID
	Algorithm   EncryptionAlgorithm
	CreateTime  int64
	CreateIndex uint64
	ModifyIndex uint64
	State       RootKeyState
	PublishTime int64

	WrappedKeys []*WrappedKey
}

func NewRootKey(meta *RootKeyMeta) *RootKey {
	return &RootKey{
		KeyID:       meta.KeyID,
		Algorithm:   meta.Algorithm,
		CreateTime:  meta.CreateTime,
		CreateIndex: meta.CreateIndex,
		ModifyIndex: meta.ModifyIndex,
		State:       meta.State,
		PublishTime: meta.PublishTime,
		WrappedKeys: []*WrappedKey{},
	}
}

func (k *RootKey) Meta() *RootKeyMeta {
	return &RootKeyMeta{
		KeyID:       k.KeyID,
		Algorithm:   k.Algorithm,
		CreateTime:  k.CreateTime,
		CreateIndex: k.CreateIndex,
		ModifyIndex: k.ModifyIndex,
		State:       k.State,
		PublishTime: k.PublishTime,
	}
}

func (k *RootKey) Copy() *RootKey {
	if k == nil {
		return nil
	}
	out := *k
	out.WrappedKeys = helper.CopySlice(k.WrappedKeys)
	return &out
}

// IsActive indicates this key is the one currently being used for crypto
// operations (at most one key can be Active)
func (k *RootKey) IsActive() bool {
	return k.State == RootKeyStateActive
}

// MakeActive returns a copy of the RootKey with the state set to active
func (k *RootKey) MakeActive() *RootKey {
	out := k.Copy()
	if out != nil {
		out.State = RootKeyStateActive
		out.PublishTime = 0
	}
	return out
}

// IsRekeying indicates that variables encrypted with this key should be
// rekeyed
func (k *RootKey) IsRekeying() bool {
	return k.State == RootKeyStateRekeying
}

// MakeRekeying returns a copy of the RootKey with the state set to rekeying
func (k *RootKey) MakeRekeying() *RootKey {
	out := k.Copy()
	if out != nil {
		out.State = RootKeyStateRekeying
	}
	return out
}

// MakePrepublished returns a copy of the RootKey with the state set to
// prepublished at the time t
func (k *RootKey) MakePrepublished(t int64) *RootKey {
	out := k.Copy()
	if out != nil {
		out.PublishTime = t
		out.State = RootKeyStatePrepublished
	}
	return out
}

// IsPrepublished indicates that this key has been published and is pending
// being promoted to active
func (k *RootKey) IsPrepublished() bool {
	return k.State == RootKeyStatePrepublished
}

// MakeInactive returns a copy of the RootKey with the state set to inactive
func (k *RootKey) MakeInactive() *RootKey {
	out := k.Copy()
	if out != nil {
		out.State = RootKeyStateInactive
	}
	return out
}

// IsInactive indicates that this key is no longer being used to encrypt new
// variables or workload identities.
func (k *RootKey) IsInactive() bool {
	return k.State == RootKeyStateInactive || k.State == RootKeyStateDeprecated
}

// WrappedKey represents key material encrypted by a specific KMS wrapping
// plugin. A slice of these are stored in RootKeys in Raft.
type WrappedKey struct {
	// Provider is the KMS wrapping plugin
	Provider string

	// ProviderID is the identifier of the specific instance of the KMS wrapping
	// plugin, for Nomad Enterprise where you might have multiple KMS of the
	// same kind for HA (ex. 2 Vaults)
	ProviderID string

	// WrappedDataEncryptionKey is the encrypted DEK used for encrypting
	// Variables. The BlobInfo includes everything needed for the KMS to decrypt
	// it except the KEK.
	WrappedDataEncryptionKey *wrapping.BlobInfo

	// WrappedRSAKey is the encrypted DEK used for signing Workload
	// Identities. The BlobInfo includes everything needed for the KMS to
	// decrypt it except the KEK.
	WrappedRSAKey *wrapping.BlobInfo

	// WrappedECDSAKey is the encrypted ECDSA private key used for signing
	// Workload Identities when the root key was created with an ECDSA signing
	// algorithm. It is nil for root keys that use an RSA signing key.
	WrappedECDSAKey *wrapping.BlobInfo

	// SigningAlgorithm is the JWA algorithm the root key signs workload
	// identities with. See UnwrappedRootKey.SigningAlgorithm. It is not secret,
	// but is stored next to the wrapped signing key so that the key can be
	// rebuilt from a single WrappedKey.
	SigningAlgorithm string

	// KeyEncryptionKey is the cleartext KEK, and is only included in the struct
	// we write to Raft when using the AEAD plugin
	KeyEncryptionKey []byte
}

func (w *WrappedKey) Copy() *WrappedKey {
	if w == nil {
		return nil
	}
	out := *w
	copy(out.KeyEncryptionKey, w.KeyEncryptionKey)
	out.WrappedDataEncryptionKey = proto.Clone(w.WrappedDataEncryptionKey).(*wrapping.BlobInfo)
	out.WrappedRSAKey = proto.Clone(w.WrappedRSAKey).(*wrapping.BlobInfo)
	if w.WrappedECDSAKey != nil {
		out.WrappedECDSAKey = proto.Clone(w.WrappedECDSAKey).(*wrapping.BlobInfo)
	}
	return &out
}

// RootKeyMeta is the metadata used to refer to a RootKey. It's a "stub" of the
// RootKey and gets used in RPC responses
type RootKeyMeta struct {
	KeyID       string // UUID
	Algorithm   EncryptionAlgorithm
	CreateTime  int64
	CreateIndex uint64
	ModifyIndex uint64
	State       RootKeyState
	PublishTime int64
}

// KEKProviderName enum are the built-in KEK providers.
type KEKProviderName string

// String returns the string representation of the KEKProviderName and satisfies
// the fmt.Stringer interface.
func (n KEKProviderName) String() string { return string(n) }

const (
	KEKProviderAEAD          KEKProviderName = "aead"
	KEKProviderAWSKMS        KEKProviderName = "awskms"
	KEKProviderAzureKeyVault KEKProviderName = "azurekeyvault"
	KEKProviderGCPCloudKMS   KEKProviderName = "gcpckms"
	KEKProviderVaultTransit  KEKProviderName = "transit"
)

// KEKProviderConfig is the server configuration for an external KMS provider
// the server will use as a Key Encryption Key (KEK) for encrypting/decrypting
// the DEK.
type KEKProviderConfig struct {
	Provider KEKProviderName   `hcl:",key"`
	Name     string            `hcl:"name"`
	Active   bool              `hcl:"active"`
	Config   map[string]string `hcl:"-" json:"-"`

	// ExtraKeysHCL gets used by HCL to surface unknown keys. The parser will
	// then read these keys to create the Config map, so that we don't need a
	// nested "config" block/map in the config file
	ExtraKeysHCL []string `hcl:",unusedKeys" json:"-"`
}

// Validate checks that the KEKProviderConfig is valid.
func (c *KEKProviderConfig) Validate() error {

	if c == nil {
		return nil
	}

	switch c.Provider {
	case KEKProviderAEAD, KEKProviderAWSKMS, KEKProviderAzureKeyVault,
		KEKProviderGCPCloudKMS, KEKProviderVaultTransit:
		return nil
	default:
		return fmt.Errorf("unknown keyring provider: %q", c.Provider)
	}
}

func (c *KEKProviderConfig) Copy() *KEKProviderConfig {
	return &KEKProviderConfig{
		Provider: c.Provider,
		Active:   c.Active,
		Name:     c.Name,
		Config:   maps.Clone(c.Config),
	}
}

// Merge is used to merge two configurations. Note that Provider and Name should
// always be identical before we merge.
func (c *KEKProviderConfig) Merge(o *KEKProviderConfig) *KEKProviderConfig {
	result := c.Copy()
	result.Active = o.Active
	maps.Copy(result.Config, o.Config)
	return result
}

func (c *KEKProviderConfig) ID() string {
	if c.Name == "" {
		return c.Provider.String()
	}
	return c.Provider.String() + "." + c.Name
}

// RootKeyState enum describes the lifecycle of a root key.
type RootKeyState string

const (
	RootKeyStateInactive     RootKeyState = "inactive"
	RootKeyStateActive       RootKeyState = "active"
	RootKeyStateRekeying     RootKeyState = "rekeying"
	RootKeyStatePrepublished RootKeyState = "prepublished"

	// RootKeyStateDeprecated is, itself, deprecated and is no longer in
	// use. For backwards compatibility, any existing keys with this state will
	// be treated as RootKeyStateInactive
	RootKeyStateDeprecated RootKeyState = "deprecated"
)

// NewRootKeyMeta returns a new RootKeyMeta with default values
func NewRootKeyMeta() *RootKeyMeta {
	now := time.Now().UTC().UnixNano()
	return &RootKeyMeta{
		KeyID:      uuid.Generate(),
		Algorithm:  EncryptionAlgorithmAES256GCM,
		State:      RootKeyStateInactive,
		CreateTime: now,
	}
}

// IsActive indicates this key is the one currently being used for crypto
// operations (at most one key can be Active)
func (rkm *RootKeyMeta) IsActive() bool {
	return rkm.State == RootKeyStateActive
}

// IsPrepublished indicates that this key has been published and is pending
// being promoted to active
func (rkm *RootKeyMeta) IsPrepublished() bool {
	return rkm.State == RootKeyStatePrepublished
}

// IsInactive indicates that this key is no longer being used to encrypt new
// variables or workload identities.
func (rkm *RootKeyMeta) IsInactive() bool {
	return rkm.State == RootKeyStateInactive || rkm.State == RootKeyStateDeprecated
}

func (rkm *RootKeyMeta) Copy() *RootKeyMeta {
	if rkm == nil {
		return nil
	}
	out := *rkm
	return &out
}

func (rkm *RootKeyMeta) Validate() error {
	if rkm == nil {
		return fmt.Errorf("root key metadata is required")
	}
	if rkm.KeyID == "" || !helper.IsUUID(rkm.KeyID) {
		return fmt.Errorf("root key UUID is required")
	}
	if rkm.Algorithm == "" {
		return fmt.Errorf("root key algorithm is required")
	}
	switch rkm.State {
	case RootKeyStateInactive, RootKeyStateActive,
		RootKeyStateRekeying, RootKeyStateDeprecated, RootKeyStatePrepublished:
	default:
		return fmt.Errorf("root key state %q is invalid", rkm.State)
	}
	return nil
}

// KeyEncryptionKeyWrapper is a flattened version of the WrappedRootKeys struct
// that gets serialized to disk for a keyset when using the legacy on-disk
// keystore with the AEAD KMS wrapper. This struct includes the server-specific
// key-wrapping key (KEK). This struct should never be sent over RPC or written
// to Raft.
type KeyEncryptionKeyWrapper struct {
	Meta *RootKeyMeta

	Provider                 string             `json:"Provider,omitempty"`
	ProviderID               string             `json:"ProviderID,omitempty"`
	WrappedDataEncryptionKey *wrapping.BlobInfo `json:"WrappedDEK,omitempty"`
	WrappedRSAKey            *wrapping.BlobInfo `json:"WrappedRSAKey,omitempty"`
	WrappedECDSAKey          *wrapping.BlobInfo `json:"WrappedECDSAKey,omitempty"`
	SigningAlgorithm         string             `json:"SigningAlgorithm,omitempty"`
	KeyEncryptionKey         []byte             `json:"KEK,omitempty"`

	// These fields were used for AEAD before we added support for external
	// KMS. The wrapped key returned from the go-kms-wrapper library includes
	// the ciphertext but we need all the fields in order to decrypt. We'll
	// leave these fields so we can load keys from older servers.
	EncryptedDataEncryptionKey []byte `json:"DEK,omitempty"`
	EncryptedRSAKey            []byte `json:"RSAKey,omitempty"`
}

// EncryptionAlgorithm chooses which algorithm is used for
// encrypting / decrypting entries with this key
type EncryptionAlgorithm string

const (
	EncryptionAlgorithmAES256GCM EncryptionAlgorithm = "aes256-gcm"
)

// KeyringRotateRootKeyRequest is the argument to the Keyring.Rotate RPC
type KeyringRotateRootKeyRequest struct {
	Algorithm   EncryptionAlgorithm
	Full        bool
	PublishTime int64
	WriteRequest
}

// KeyringRotateRootKeyResponse returns the full key metadata
type KeyringRotateRootKeyResponse struct {
	Key *RootKeyMeta
	WriteMeta
}

// KeyringListRootKeyMetaRequest is the argument to the Keyring.List RPC
type KeyringListRootKeyMetaRequest struct {
	QueryOptions
}

// KeyringListRootKeyMetaRequest is the response value of the List RPC
type KeyringListRootKeyMetaResponse struct {
	Keys []*RootKeyMeta
	QueryMeta
}

// KeyringUpdateRootKeyRequest is used internally for key replication
// only and for keyring restores. The RootKeyMeta will be extracted
// for applying to the FSM with the KeyringUpdateRootKeyMetaRequest
// (see below)
type KeyringUpdateRootKeyRequest struct {
	RootKey *UnwrappedRootKey
	Rekey   bool
	WriteRequest
}

type KeyringUpdateRootKeyResponse struct {
	WriteMeta
}

// KeyringUpsertWrappedRootKeyRequest is used by the leader during keyring
// initialization and when keys are rotated, to write a new wrapped root key to
// Raft.
type KeyringUpsertWrappedRootKeyRequest struct {
	WrappedRootKeys *RootKey
	Rekey           bool
	WriteRequest
}

// KeyringGetRootKeyRequest is used internally for key replication
// only and for keyring restores.
type KeyringGetRootKeyRequest struct {
	KeyID string
	QueryOptions
}

type KeyringGetRootKeyResponse struct {
	Key *UnwrappedRootKey
	QueryMeta
}

// KeyringUpdateRootKeyMetaRequest is used internally for key
// replication so that we have a request wrapper for writing the
// metadata to the FSM without including the key material.
type KeyringUpdateRootKeyMetaRequest struct {
	RootKeyMeta *RootKeyMeta
	Rekey       bool
	WriteRequest
}

type KeyringUpdateRootKeyMetaResponse struct {
	WriteMeta
}

type KeyringDeleteRootKeyRequest struct {
	KeyID string
	Force bool
	WriteRequest
}

type KeyringDeleteRootKeyResponse struct {
	WriteMeta
}

// KeyringListPublicResponse lists public key components of signing keys. Used
// to build a JWKS endpoint.
type KeyringListPublicResponse struct {
	PublicKeys []*KeyringPublicKey

	// RotationThreshold exposes root_key_rotation_threshold so that HTTP
	// endpoints may set a reasonable cache control header informing consumers
	// when to expect a new key.
	RotationThreshold time.Duration

	QueryMeta
}

// KeyringPublicKey is the public key component of a signing key. Used to build
// a JWKS endpoint.
type KeyringPublicKey struct {
	KeyID string

	// PublicKey must be read via GetPublicKey for use with cryptographic
	// functions such as go-jose's Claims(pubKey, claims) as those functions
	// inspect the concrete type to vary behavior.
	PublicKey []byte

	// Algorithm should be the JWT "alg" parameter. So "EdDSA" for Ed25519 public
	// keys used to validate signatures.
	//
	// The PublicKey encoding depends on the algorithm: raw bytes for EdDSA,
	// PKCS #1 DER for RS256, RS384 and RS512, and PKIX DER for ES384 and
	// ES512.
	Algorithm string

	// Use should be the JWK "use" parameter as defined in
	// https://datatracker.ietf.org/doc/html/rfc7517#section-4.2.
	//
	// "sig" and "enc" being the two standard values with "sig" being the use for
	// workload identity JWT signing.
	Use string

	// CreateTime + root_key_rotation_threshold = when consumers should look for
	// a new key. Therefore this field can be used for cache control.
	CreateTime int64
}

// GetPublicKey returns the concrete PublicKey type. This *must* be used to
// retrieve the public key as functions such as go-jose's Claims(pubKey,
// claims) inspect pubKey's concrete type.
func (pubKey *KeyringPublicKey) GetPublicKey() (any, error) {
	switch alg := pubKey.Algorithm; alg {

	case PubKeyAlgEdDSA:
		// Convert public key bytes to an ed25519 public key
		return ed25519.PublicKey(pubKey.PublicKey), nil

	case PubKeyAlgRS256, PubKeyAlgRS384, PubKeyAlgRS512:
		// PEM -> rsa.PublickKey
		rsaPubKey, err := x509.ParsePKCS1PublicKey(pubKey.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("error parsing %s public key: %w", alg, err)
		}
		return rsaPubKey, nil

	case PubKeyAlgES384, PubKeyAlgES512:
		// PKIX DER -> ecdsa.PublicKey
		parsed, err := x509.ParsePKIXPublicKey(pubKey.PublicKey)
		if err != nil {
			return nil, fmt.Errorf("error parsing %s public key: %w", alg, err)
		}
		ecdsaPubKey, ok := parsed.(*ecdsa.PublicKey)
		if !ok {
			return nil, fmt.Errorf("error parsing %s public key: unexpected key type %T", alg, parsed)
		}
		if curveAlg, err := ECDSACurveAlgorithm(ecdsaPubKey.Curve); err != nil || curveAlg != alg {
			return nil, fmt.Errorf("error parsing %s public key: curve %s does not match algorithm",
				alg, ecdsaPubKey.Curve.Params().Name)
		}
		return ecdsaPubKey, nil

	default:
		return nil, fmt.Errorf("unknown algorithm: %q", alg)
	}
}

// ECDSACurveAlgorithm returns the JWA signing algorithm Nomad uses for an ECDSA
// key on the given curve, or an error if the curve is not supported.
func ECDSACurveAlgorithm(curve elliptic.Curve) (string, error) {
	switch curve {
	case elliptic.P384():
		return PubKeyAlgES384, nil
	case elliptic.P521():
		return PubKeyAlgES512, nil
	default:
		name := "unknown"
		if curve != nil {
			name = curve.Params().Name
		}
		return "", fmt.Errorf("unsupported ecdsa curve %q", name)
	}
}

const (
	// DefaultIdentitySigningRSAKeySize is the RSA key size used for RS256
	// workload identity signing keys when none is configured.
	//
	// RSA keys of this size provide 112 bits of security, below the 3072-bit
	// minimum that guidance such as CNSA requires. Their use for workload
	// identity signing is deprecated in favor of
	// RecommendedIdentitySigningRSAKeySize or larger.
	// It remains the default for RS256 and is still supported, and no removal
	// version has been set.
	DefaultIdentitySigningRSAKeySize = 2048

	// RecommendedIdentitySigningRSAKeySize is the smallest RSA key size that
	// is not deprecated for workload identity signing. It is the default and
	// the minimum RSA key size for RS384 and RS512: pairing a SHA-384 or
	// SHA-512 signature with a 2048-bit RSA key would not add any security.
	RecommendedIdentitySigningRSAKeySize = 3072
)

// IdentitySigningAlgorithms are the JWA signing algorithms that operators can
// select for new root keys.
var IdentitySigningAlgorithms = []string{
	PubKeyAlgRS256, PubKeyAlgRS384, PubKeyAlgRS512, PubKeyAlgES384, PubKeyAlgES512}

// IdentitySigningRSAAlgorithms are the JWA signing algorithms in
// IdentitySigningAlgorithms that use an RSA key.
var IdentitySigningRSAAlgorithms = []string{PubKeyAlgRS256, PubKeyAlgRS384, PubKeyAlgRS512}

// IdentitySigningRSAKeySizes are the RSA key sizes, in bits, that operators can
// select for new RSA root keys. RS384 and RS512 do not accept sizes below
// RecommendedIdentitySigningRSAKeySize.
var IdentitySigningRSAKeySizes = []int{2048, 3072, 4096}

// IdentitySigningConfig controls the type of signing key generated for new
// root keys, and therefore the algorithm used to sign workload identities,
// node identities and other JWTs Nomad issues. Existing root keys keep their
// signing key until they are rotated out.
type IdentitySigningConfig struct {
	// Algorithm is the JWA signing algorithm: one of RS256 (the default),
	// RS384, RS512, ES384 or ES512. RS256 is deprecated for workload identity
	// signing but remains the default; see PubKeyAlgRS256.
	Algorithm string

	// RSAKeySize is the size in bits of RSA keys generated for the RS256,
	// RS384 and RS512 algorithms. Zero selects the default for the
	// algorithm: DefaultIdentitySigningRSAKeySize (deprecated, see its
	// comment) for RS256 and RecommendedIdentitySigningRSAKeySize for RS384
	// and RS512.
	RSAKeySize int
}

// DefaultIdentitySigningConfig returns the default identity signing
// configuration, which generates an RSA-2048 key used with RS256.
func DefaultIdentitySigningConfig() *IdentitySigningConfig {
	return &IdentitySigningConfig{
		Algorithm: PubKeyAlgRS256,
	}
}

// Copy returns a copy of the identity signing configuration.
func (c *IdentitySigningConfig) Copy() *IdentitySigningConfig {
	if c == nil {
		return nil
	}
	nc := *c
	return &nc
}

// IsRSA returns true if the configuration selects an RSA algorithm. A nil
// configuration selects the default RS256 algorithm.
func (c *IdentitySigningConfig) IsRSA() bool {
	return c == nil || slices.Contains(IdentitySigningRSAAlgorithms, c.Algorithm)
}

// IsRS256 returns true if the configuration selects the RS256 algorithm, which
// is the only algorithm that servers older than the minimum version for
// configurable signing algorithms can sign and verify with. A nil
// configuration selects the default RS256 algorithm.
func (c *IdentitySigningConfig) IsRS256() bool {
	return c == nil || c.Algorithm == PubKeyAlgRS256
}

// minRSAKeySize returns the smallest RSA key size accepted for the algorithm,
// which is also its default.
func (c *IdentitySigningConfig) minRSAKeySize() int {
	if c.IsRS256() {
		return DefaultIdentitySigningRSAKeySize
	}
	return RecommendedIdentitySigningRSAKeySize
}

// EffectiveRSAKeySize returns the RSA key size used for new root keys: the
// configured size or the default for the algorithm. It is only meaningful if
// IsRSA returns true.
func (c *IdentitySigningConfig) EffectiveRSAKeySize() int {
	if c == nil || c.RSAKeySize == 0 {
		return c.minRSAKeySize()
	}
	return c.RSAKeySize
}

// Validate checks that the identity signing configuration is valid.
func (c *IdentitySigningConfig) Validate() error {
	if c == nil {
		return nil
	}

	if !slices.Contains(IdentitySigningAlgorithms, c.Algorithm) {
		return fmt.Errorf("algorithm %q is not supported, must be one of %v",
			c.Algorithm, IdentitySigningAlgorithms)
	}

	if c.RSAKeySize != 0 {
		if !c.IsRSA() {
			return fmt.Errorf("rsa_key_size can only be set when algorithm is one of %v",
				IdentitySigningRSAAlgorithms)
		}
		if minSize := c.minRSAKeySize(); c.RSAKeySize < minSize {
			return fmt.Errorf("rsa_key_size must be at least %d bits when algorithm is %q",
				minSize, c.Algorithm)
		}
		if !slices.Contains(IdentitySigningRSAKeySizes, c.RSAKeySize) {
			return fmt.Errorf("rsa_key_size %d is not supported, must be one of %v",
				c.RSAKeySize, IdentitySigningRSAKeySizes)
		}
	}

	return nil
}

// KeyringGetConfigResponse is the response for Keyring.GetConfig RPCs.
type KeyringGetConfigResponse struct {
	OIDCDiscovery *OIDCDiscoveryConfig
}

// OIDCDiscoveryConfig represents the response to OIDC Discovery requests
// usually at: /.well-known/openid-configuration
//
// Only the fields Nomad uses are implemented since many fields in the
// specification are not relevant to Nomad's use case:
// https://openid.net/specs/openid-connect-discovery-1_0.html
type OIDCDiscoveryConfig struct {
	Issuer        string   `json:"issuer"`
	JWKS          string   `json:"jwks_uri"`
	IDTokenAlgs   []string `json:"id_token_signing_alg_values_supported"`
	ResponseTypes []string `json:"response_types_supported"`
	Subjects      []string `json:"subject_types_supported"`
}

// NewOIDCDiscoveryConfig returns a populated OIDCDiscoveryConfig or an error.
func NewOIDCDiscoveryConfig(issuer string) (*OIDCDiscoveryConfig, error) {
	if issuer == "" {
		// url.JoinPath doesn't mind empty strings, so check for it specifically.
		// Likely a programming error as we shouldn't even be trying to create OIDC
		// Discovery configurations without an issuer explicitly set.
		return nil, fmt.Errorf("issuer must not be empty")
	}

	jwksURL, err := url.JoinPath(issuer, JWKSPath)
	if err != nil {
		return nil, fmt.Errorf("error determining jwks path: %w", err)
	}

	disc := &OIDCDiscoveryConfig{
		Issuer: issuer,
		JWKS:   jwksURL,

		// RS256 is required by the OIDC spec and some third parties such as AWS's
		// IAM OIDC Identity Provider. Prior to v1.7 Nomad default to EdDSA so
		// advertise support for backward compatibility. Other algorithms are
		// added with WithAlgorithms when they are configured or in use.
		IDTokenAlgs: []string{PubKeyAlgRS256, PubKeyAlgEdDSA},

		ResponseTypes: []string{"code"},
		Subjects:      []string{"public"},
	}

	return disc, nil
}

// WithAlgorithms returns a copy of the discovery configuration with the given
// signing algorithms appended to IDTokenAlgs. Duplicates and empty values are
// skipped and the order of existing entries is preserved.
func (c *OIDCDiscoveryConfig) WithAlgorithms(algs ...string) *OIDCDiscoveryConfig {
	if c == nil {
		return nil
	}
	out := *c
	out.ResponseTypes = slices.Clone(c.ResponseTypes)
	out.Subjects = slices.Clone(c.Subjects)
	out.IDTokenAlgs = slices.Clone(c.IDTokenAlgs)
	for _, alg := range algs {
		if alg != "" && !slices.Contains(out.IDTokenAlgs, alg) {
			out.IDTokenAlgs = append(out.IDTokenAlgs, alg)
		}
	}
	return &out
}
