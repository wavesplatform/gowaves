package proto_test

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/cryptotest"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

const weakKeysTestScheme = proto.TestNetScheme

// weakTestKeys returns some weak public keys, the whole list is tested in the package crypto.
func weakTestKeys(t *testing.T) []crypto.PublicKey {
	var keys []crypto.PublicKey
	for _, s := range []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000080",
		"e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
	} {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		pk, err := crypto.NewPublicKeyFromBytes(b)
		require.NoError(t, err)
		keys = append(keys, pk)
	}
	return keys
}

func newWeakKeysTestBlock(
	t *testing.T, version proto.BlockVersion, generator crypto.PublicKey, txs ...proto.Transaction,
) *proto.Block {
	const timestamp, baseTarget = 1, 100
	parent := proto.NewBlockIDFromSignature(crypto.Signature{1})
	genSignature := make([]byte, crypto.DigestSize)
	if version >= proto.ProtobufBlockVersion {
		parent = proto.NewBlockIDFromDigest(crypto.Digest{1})
		genSignature = make([]byte, crypto.ProofSize)
	}
	b, err := proto.CreateBlock(txs, timestamp, parent, generator,
		proto.NxtConsensus{BaseTarget: baseTarget, GenSignature: genSignature}, version, nil, -1, weakKeysTestScheme,
		nil, nil)
	require.NoError(t, err)
	return b
}

// signedBytes returns the bytes of the block that are signed by its generator.
func signedBytes(t *testing.T, b *proto.Block) []byte {
	if b.Version >= proto.ProtobufBlockVersion {
		body, err := b.MarshalHeaderToProtobufWithoutSignature(weakKeysTestScheme)
		require.NoError(t, err)
		return body
	}
	buf := new(bytes.Buffer)
	_, err := b.WriteToWithoutSignature(buf, weakKeysTestScheme)
	require.NoError(t, err)
	return buf.Bytes()
}

// forgeBlockSignature signs the block of a weak key. The signature itself is valid.
func forgeBlockSignature(t *testing.T, b *proto.Block) {
	body := signedBytes(t, b)
	b.BlockSignature = cryptotest.ForgeWeakKeySignature(t, b.GeneratorPublicKey, body)
	require.True(t, crypto.Verify(b.GeneratorPublicKey, b.BlockSignature, body))
	require.NoError(t, b.GenerateBlockID(weakKeysTestScheme))
}

func assertBlockSignature(t *testing.T, expected bool, b *proto.Block) {
	t.Helper()
	ok, err := b.VerifySignature(weakKeysTestScheme)
	require.NoError(t, err)
	assert.Equal(t, expected, ok)
}

func TestBlockVerifySignatureWeakGenerator(t *testing.T) {
	sk, pk, err := crypto.GenerateKeyPair([]byte("strong generator"))
	require.NoError(t, err)
	for version := proto.PlainBlockVersion; version <= proto.ProtobufBlockVersion; version++ {
		t.Run(fmt.Sprintf("version %d/strong", version), func(t *testing.T) {
			b := newWeakKeysTestBlock(t, version, pk)
			require.NoError(t, b.Sign(weakKeysTestScheme, sk))
			assertBlockSignature(t, true, b)
		})
		for _, weak := range weakTestKeys(t) {
			t.Run(fmt.Sprintf("version %d/%s", version, weak.String()), func(t *testing.T) {
				b := newWeakKeysTestBlock(t, version, weak)
				forgeBlockSignature(t, b)
				assertBlockSignature(t, false, b)
			})
		}
	}
}

func TestBlockVerifySignatureWeakChallengedGenerator(t *testing.T) {
	challengerSK, challengerPK, err := crypto.GenerateKeyPair([]byte("challenger"))
	require.NoError(t, err)
	challengedSK, challengedPK, err := crypto.GenerateKeyPair([]byte("challenged"))
	require.NoError(t, err)
	strong := func(sk crypto.SecretKey) func(t *testing.T, b *proto.Block) {
		return func(t *testing.T, b *proto.Block) { require.NoError(t, b.Sign(weakKeysTestScheme, sk)) }
	}
	// challenge makes a block of the challenger with the challenged header of the other generator.
	challenge := func(
		t *testing.T, challenger, challenged crypto.PublicKey, signBlock, signOriginal func(*testing.T, *proto.Block),
	) *proto.Block {
		stateHash, wrongStateHash := crypto.Digest{2}, crypto.Digest{3}
		original := newWeakKeysTestBlock(t, proto.ProtobufBlockVersion, challenged)
		original.StateHash = &wrongStateHash
		signOriginal(t, original)
		assert.True(t, crypto.Verify(challenged, original.BlockSignature, signedBytes(t, original)))

		b := newWeakKeysTestBlock(t, proto.ProtobufBlockVersion, challenger)
		b.StateHash = &stateHash
		b.ChallengedHeader = &proto.ChallengedHeader{
			Timestamp:          original.Timestamp,
			NxtConsensus:       original.NxtConsensus,
			Features:           original.Features,
			GeneratorPublicKey: original.GeneratorPublicKey,
			RewardVote:         original.RewardVote,
			StateHash:          original.StateHash,
			BlockSignature:     original.BlockSignature,
		}
		signBlock(t, b)
		return b
	}
	t.Run("strong keys", func(t *testing.T) {
		assertBlockSignature(t, true,
			challenge(t, challengerPK, challengedPK, strong(challengerSK), strong(challengedSK)))
	})
	for _, weak := range weakTestKeys(t) {
		t.Run("challenged/"+weak.String(), func(t *testing.T) {
			assertBlockSignature(t, false,
				challenge(t, challengerPK, weak, strong(challengerSK), forgeBlockSignature))
		})
		t.Run("challenger/"+weak.String(), func(t *testing.T) {
			assertBlockSignature(t, false,
				challenge(t, weak, challengedPK, forgeBlockSignature, strong(challengedSK)))
		})
	}
}

// TestMicroBlockWeakSender checks that the signature of a microblock itself is verified without the check for weak
// keys, the same as in the Scala node. Such a microblock is still useless, because the extended block is rejected.
func TestMicroBlockWeakSender(t *testing.T) {
	recipientSK, recipientPK, err := crypto.GenerateKeyPair([]byte("recipient"))
	require.NoError(t, err)
	recipient, err := proto.NewAddressFromPublicKey(weakKeysTestScheme, recipientPK)
	require.NoError(t, err)
	const amount, fee, ts = 1, 100_000, 1
	waves := proto.NewOptionalAssetWaves()
	tx := proto.NewUnsignedTransferWithSig(recipientPK, waves, waves, ts, amount, fee,
		proto.NewRecipientFromAddress(recipient), nil)
	require.NoError(t, tx.Sign(weakKeysTestScheme, recipientSK))

	for _, version := range []proto.BlockVersion{proto.NgBlockVersion, proto.ProtobufBlockVersion} {
		for _, weak := range weakTestKeys(t) {
			t.Run(fmt.Sprintf("version %d/%s", version, weak.String()), func(t *testing.T) {
				key := newWeakKeysTestBlock(t, version, weak)
				forgeBlockSignature(t, key)
				extended := newWeakKeysTestBlock(t, version, weak, tx)
				forgeBlockSignature(t, extended)
				micro := &proto.MicroBlock{
					VersionField:          version,
					Reference:             key.BlockID(),
					TotalResBlockSigField: extended.BlockSignature,
					TotalBlockID:          extended.BlockID(),
					TransactionCount:      1,
					Transactions:          proto.Transactions{tx},
					SenderPK:              weak,
				}
				body := new(bytes.Buffer)
				_, wErr := micro.WriteWithoutSignature(weakKeysTestScheme, body)
				require.NoError(t, wErr)
				micro.Signature = cryptotest.ForgeWeakKeySignature(t, weak, body.Bytes())

				ok, vErr := micro.VerifySignature(weakKeysTestScheme)
				require.NoError(t, vErr)
				assert.True(t, ok, "the signature of the microblock")

				b, aErr := proto.AppendMicroBlock(key, micro, weakKeysTestScheme)
				require.NoError(t, aErr)
				b.BlockSignature = micro.TotalResBlockSigField
				require.True(t, crypto.Verify(b.GeneratorPublicKey, b.BlockSignature, signedBytes(t, b)))
				assertBlockSignature(t, false, b)
			})
		}
	}
}
