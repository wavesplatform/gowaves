package crypto

import (
	"bytes"
	"crypto/sha512"

	edwards "filippo.io/edwards25519"
)

const (
	Ed25519PublicKeySize = 32
	Ed25519SignatureSize = 64
)

// ed25519OrderMinusOne returns L-1, where L = 2^252 + 27742317777372353535851937790883648493 is the
// order of the prime-order subgroup. A Scalar cannot hold L itself, so [L]A is computed as [L-1]A + A.
func ed25519OrderMinusOne() *edwards.Scalar {
	b := []byte{
		0xec, 0xd3, 0xf5, 0x5c, 0x1a, 0x63, 0x12, 0x58, 0xd6, 0x9c, 0xf7, 0xa2, 0xde, 0xf9, 0xde, 0x14,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10,
	}
	s, err := edwards.NewScalar().SetCanonicalBytes(b)
	if err != nil {
		panic(err)
	}
	return s
}

// Ed25519VerifyCofactored verifies an Ed25519 signature the way BouncyCastle does it in Scala's ed25519Verify:
// Ed25519.validatePublicKeyFullExport followed by Ed25519.verify.
//
// The rule is:
//  1. the public key A decodes, its encoding is canonical, A is not the neutral element and A lies in
//     the prime-order subgroup ([L]A is the neutral element);
//  2. R (the first 32 bytes of the signature) decodes and its encoding is canonical; small-order R is allowed;
//  3. S (the last 32 bytes of the signature) is below L;
//  4. k = SHA-512(R || A || message) mod L;
//  5. the signature is valid if [8]([S]B - [k]A - R) is the neutral element.
//
// Do not use crypto/ed25519 instead: its verification is cofactorless and it accepts public keys outside the
// prime-order subgroup, so for crafted inputs it gives a different answer than Scala, which would fork the nodes.
// Note also that the Ride function ed25519Verify is unrelated to sigVerify, which verifies Curve25519
// (XEdDSA-like) signatures of Waves accounts.
func Ed25519VerifyCofactored(message, signature, publicKey []byte) bool {
	if len(publicKey) != Ed25519PublicKeySize || len(signature) != Ed25519SignatureSize {
		return false
	}
	a, ok := decodeCanonicalPoint(publicKey)
	if !ok {
		return false
	}
	identity := edwards.NewIdentityPoint()
	if a.Equal(identity) == 1 {
		return false
	}
	la := new(edwards.Point).ScalarMult(ed25519OrderMinusOne(), a)
	la.Add(la, a)
	if la.Equal(identity) != 1 { // Public key is not in the prime-order subgroup.
		return false
	}
	r, ok := decodeCanonicalPoint(signature[:32])
	if !ok {
		return false
	}
	s, err := edwards.NewScalar().SetCanonicalBytes(signature[32:])
	if err != nil { // S >= L.
		return false
	}
	h := sha512.New()
	h.Write(signature[:32])
	h.Write(publicKey)
	h.Write(message)
	k, err := edwards.NewScalar().SetUniformBytes(h.Sum(nil))
	if err != nil {
		return false // Unreachable: SHA-512 digest is always 64 bytes.
	}
	minusK := edwards.NewScalar().Negate(k)
	p := new(edwards.Point).VarTimeDoubleScalarBaseMult(minusK, a, s) // [S]B - [k]A
	p.Subtract(p, r)
	p.MultByCofactor(p)
	return p.Equal(identity) == 1
}

// decodeCanonicalPoint decodes a point and rejects non-canonical encodings, which edwards25519 accepts.
func decodeCanonicalPoint(b []byte) (*edwards.Point, bool) {
	p, err := new(edwards.Point).SetBytes(b)
	if err != nil {
		return nil, false
	}
	if !bytes.Equal(p.Bytes(), b) {
		return nil, false
	}
	return p, true
}
