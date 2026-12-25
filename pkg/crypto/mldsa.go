package crypto

import (
	"crypto/mldsa"
	"strconv"
)

// MLDSALevel is a security level of the ML-DSA signature scheme (FIPS 204).
type MLDSALevel byte

const (
	MLDSA44 MLDSALevel = iota + 1 // ML-DSA-44, NIST security category 2.
	MLDSA65                       // ML-DSA-65, NIST security category 3.
	MLDSA87                       // ML-DSA-87, NIST security category 5.
)

func (l MLDSALevel) String() string {
	p, ok := l.parameters()
	if !ok {
		return "ML-DSA(" + strconv.Itoa(int(l)) + ")"
	}
	return p.String()
}

// PublicKeySize returns the size in bytes of an encoded public key of the level, or 0 for an unknown level.
func (l MLDSALevel) PublicKeySize() int {
	p, ok := l.parameters()
	if !ok {
		return 0
	}
	return p.PublicKeySize()
}

// SignatureSize returns the size in bytes of a signature of the level, or 0 for an unknown level.
func (l MLDSALevel) SignatureSize() int {
	p, ok := l.parameters()
	if !ok {
		return 0
	}
	return p.SignatureSize()
}

func (l MLDSALevel) parameters() (mldsa.Parameters, bool) {
	switch l {
	case MLDSA44:
		return mldsa.MLDSA44(), true
	case MLDSA65:
		return mldsa.MLDSA65(), true
	case MLDSA87:
		return mldsa.MLDSA87(), true
	default:
		return mldsa.Parameters{}, false
	}
}

// MLDSAVerify verifies an ML-DSA signature of the given level in pure mode with an empty context.
// The public key and the signature are raw FIPS 204 encodings.
// It returns false for an unknown level, for a public key or signature of a wrong size,
// for a malformed public key and for an invalid signature.
func MLDSAVerify(level MLDSALevel, message, signature, publicKey []byte) bool {
	params, ok := level.parameters()
	if !ok {
		return false
	}
	// crypto/mldsa rejects wrong sizes too; checking them first skips decoding the public key.
	if len(signature) != params.SignatureSize() || len(publicKey) != params.PublicKeySize() {
		return false
	}
	pk, err := mldsa.NewPublicKey(params, publicKey)
	if err != nil {
		return false
	}
	return mldsa.Verify(pk, message, signature, nil) == nil
}
