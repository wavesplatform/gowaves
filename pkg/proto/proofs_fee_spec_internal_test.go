package proto

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProofSizeRoundTripsJSONAndRejectsOversized mirrors Scala TransactionFeeSpec "proof size" / "round-trips both
// legacy and long JSON proofs and rejects oversized proofs".
func TestProofSizeRoundTripsJSONAndRejectsOversized(t *testing.T) {
	// proofsReads.reads(proofsWrites.writes(Proofs(legacy, long))).get shouldBe proofs
	proofs := proofsOfSizes(t, LegacyMaxProofSize, RideV10MaxProofSize)
	js, err := json.Marshal(proofs)
	require.NoError(t, err)
	var read ProofsV1
	require.NoError(t, json.Unmarshal(js, &read))
	assert.Equal(t, *proofs, read)

	// proofsReads.reads(JsArray(Seq(JsString("1" * 192)))).isSuccess shouldBe true
	var base58Max ProofsV1
	assert.NoError(t, json.Unmarshal([]byte(proofsJSON(strings.Repeat("1", maxProofBase58Length))), &base58Max))
	// proofsReads.reads(JsArray(Seq(JsString("1" * 193)))).isError shouldBe true
	var base58TooLong ProofsV1
	assert.Error(t, json.Unmarshal([]byte(proofsJSON(strings.Repeat("1", maxProofBase58Length+1))), &base58TooLong))

	// proofsReads.reads(proofsWrites.writes(oversized)).isError shouldBe true
	oversized := proofsOfSizes(t, RideV10MaxProofSize+1)
	oversizedJS, err := json.Marshal(oversized)
	require.NoError(t, err)
	var oversizedRead ProofsV1
	requireProofTooLarge(t, json.Unmarshal(oversizedJS, &oversizedRead), RideV10MaxProofSize, RideV10MaxProofSize+1)

	// Proofs.fromBytes(oversized.bytes()) shouldBe Left(ToBigProof(MaxProofSizeRideV10, MaxProofSizeRideV10 + 1))
	b, err := oversized.MarshalBinary()
	require.NoError(t, err)
	var fromBytes ProofsV1
	requireProofTooLarge(t, fromBytes.UnmarshalBinary(b), RideV10MaxProofSize, RideV10MaxProofSize+1)
}

func requireProofTooLarge(t *testing.T, err error, limit, actual int) {
	t.Helper()
	var ptl *ProofTooLargeError
	require.ErrorAs(t, err, &ptl)
	assert.Equal(t, limit, ptl.Max)
	assert.Equal(t, actual, ptl.Actual)
}
