package bls

import (
	"encoding/binary"
	"fmt"

	cbls "github.com/cloudflare/circl/sign/bls"

	"github.com/wavesplatform/gowaves/pkg/crypto"
)

const (
	// PoPMessageSize is the size of the PoP message that is not bound to the sender:
	// blsPublicKey || generationPeriodStart (4 bytes, big endian).
	PoPMessageSize = PublicKeySize + 4
	// SenderBoundPoPMessageSize is the size of the PoP message that is bound to the sender:
	// blsPublicKey || generationPeriodStart (4 bytes, big endian) || senderPublicKey.
	SenderBoundPoPMessageSize = PoPMessageSize + crypto.PublicKeySize
)

// BuildPoPMessage constructs the PoP message from the BLS public key, the generation period start height and the
// optional sender's public key.
//
// The sender is nil before the Finality Improvements rules are on (feature ProvenInference),
// and the public key of the CommitToGeneration transaction's sender after. A proof that does not name its sender
// can be copied from a pending transaction into another account's commitment, which takes the BLS key for the
// period and locks its owner out. See Scala's `CommitToGenerationTransaction.mkPopMessage`.
func BuildPoPMessage(pk PublicKey, height uint32, sender *crypto.PublicKey) []byte {
	size := PoPMessageSize
	if sender != nil {
		size = SenderBoundPoPMessageSize
	}
	msg := make([]byte, size)
	copy(msg, pk[:])
	binary.BigEndian.PutUint32(msg[PublicKeySize:], height)
	if sender != nil {
		copy(msg[PoPMessageSize:], sender[:])
	}
	return msg
}

// ProvePoP creates a proof of possession (PoP) message from the given public key, height and optional sender's
// public key (see BuildPoPMessage). Then the message is signed with a given secret key.
// The function returns the PoP message and its signature.
func ProvePoP(sk SecretKey, pk PublicKey, height uint32, sender *crypto.PublicKey) ([]byte, Signature, error) {
	cpk, err := pk.toCIRCLPublicKey()
	if err != nil {
		return nil, Signature{}, fmt.Errorf("failed to prove PoP, invalid public key: %w", err)
	}
	if !cpk.Validate() {
		return nil, Signature{}, fmt.Errorf("failed to prove PoP, invalid public key")
	}
	msg := BuildPoPMessage(pk, height, sender)
	sig, err := Sign(sk, msg)
	if err != nil {
		return nil, Signature{}, fmt.Errorf("failed to prove PoP: %w", err)
	}
	return msg, sig, nil
}

// VerifyPoP verifies the proof of possession (PoP) signature for the given public key, height and optional
// sender's public key (see BuildPoPMessage). It reconstructs the PoP message and verifies the signature against it.
func VerifyPoP(pk PublicKey, height uint32, sender *crypto.PublicKey, sig Signature) (bool, error) {
	cpk, err := pk.toCIRCLPublicKey()
	if err != nil {
		return false, fmt.Errorf("failed to verify PoP, invalid public key: %w", err)
	}
	if !cpk.Validate() {
		return false, fmt.Errorf("failed to verify PoP, invalid public key")
	}
	msg := BuildPoPMessage(pk, height, sender)
	return cbls.Verify[cbls.G1](cpk, msg, sig.Bytes()), nil
}
