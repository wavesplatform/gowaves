package state

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/consensus"
	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	wkGeneratorBalance   = 100_000 * proto.PriceConstant
	wkInvalidBlockSigErr = "invalid block signature"
)

// signBlock signs the block on behalf of the account and updates its ID. The signature itself is always valid.
func (a wkAccount) signBlock(t *testing.T, b *proto.Block) {
	var body []byte
	if b.Version >= proto.ProtobufBlockVersion {
		var err error
		body, err = b.MarshalHeaderToProtobufWithoutSignature(proto.CustomNetScheme)
		require.NoError(t, err)
	} else {
		buf := new(bytes.Buffer)
		_, err := b.WriteToWithoutSignature(buf, proto.CustomNetScheme)
		require.NoError(t, err)
		body = buf.Bytes()
	}
	b.BlockSignature = a.sign(t, body)
	require.True(t, crypto.Verify(a.pk, b.BlockSignature, body))
	require.NoError(t, b.GenerateBlockID(proto.CustomNetScheme))
}

// TestWeakKeyOfBlockGenerator applies blocks of a version before 5. Their generation signatures are made without
// a secret key, so the signature of the block is the only obstacle for the one who doesn't have it. The generator of
// a block of version 5 needs a VRF proof, and there is no valid one for a weak key.
func TestWeakKeyOfBlockGenerator(t *testing.T) {
	const (
		activationHeight = proto.Height(3)
		lastHeight       = activationHeight + 1
	)
	weak := newWeakAccount(t, "0000000000000000000000000000000000000000000000000000000000000000")
	strong := newStrongAccount(t, "generator")
	c := newFIChainWithOptions(t, fiChainOptions{
		configure: func(sets *settings.BlockchainSettings) {
			sets.PreactivatedFeatures = []int16{int16(settings.FairPoS), int16(settings.NG)}
		},
		balances: map[proto.WavesAddress]uint64{weak.addr: wkGeneratorBalance, strong.addr: wkGeneratorBalance},
	}, activationHeight, settings.RideV6)

	mine := func(a wkAccount) *proto.Block {
		gsp := consensus.NXTGenerationSignatureProvider
		ref, err := c.sm.NewestHitSourceAtHeight(c.height())
		require.NoError(t, err)
		gs, err := gsp.GenerationSignature(a.pk, ref)
		require.NoError(t, err)
		hitRef, err := c.sm.NewestHitSourceAtHeight(c.pos.HeightForHit(c.height()))
		require.NoError(t, err)
		hs, err := gsp.HitSource(a.pk, hitRef)
		require.NoError(t, err)
		b := c.newBlock(blockTemplate{miner: chainAccount{pk: a.pk, addr: a.addr}}, proto.NgBlockVersion, gs, hs)
		a.signBlock(t, b)
		return b
	}
	for height := c.height() + 1; height <= lastHeight; height++ {
		activated, err := c.sm.IsActiveAtHeight(int16(settings.RideV6), height)
		require.NoError(t, err)
		require.Equal(t, height >= activationHeight, activated)

		require.ErrorContains(t, c.apply(mine(weak)), wkInvalidBlockSigErr, "height %d", height)
		require.Equal(t, height-1, c.height())
		require.NoError(t, c.apply(mine(strong)), "height %d", height)
		require.Equal(t, height, c.height())
	}
}

// TestWeakKeyOfVRFProof checks that the generator key of a VRF proof is checked if Ride V6 is active at the height of
// the parent block. There is no valid proof for a weak key, so only the error depends on the activation.
func TestWeakKeyOfVRFProof(t *testing.T) {
	const (
		activationHeight = proto.Height(3)
		lastHeight       = activationHeight + 2
		validatorErr     = "invalid hit source"
		stateErr         = "invalid VRF"
	)
	weak := newWeakAccount(t, "0000000000000000000000000000000000000000000000000000000000000000")
	c := newFIChainWithOptions(t, fiChainOptions{
		balances: map[proto.WavesAddress]uint64{weak.addr: wkGeneratorBalance},
	}, activationHeight, settings.RideV6)

	for height := c.height() + 1; height <= lastHeight; height++ {
		expectedValidatorErr, expectedStateErr := validatorErr, stateErr
		if height > activationHeight { // The key is not checked in the block at the activation height itself.
			expectedValidatorErr, expectedStateErr = wkWeakKeyError, wkWeakKeyError
		}
		valid := c.mine()
		refHS, err := c.sm.NewestHitSourceAtHeight(c.pos.HeightForHit(height - 1))
		require.NoError(t, err)
		hs, err := consensus.VRFGenerationSignatureProvider.HitSource(c.miner.sk, refHS)
		require.NoError(t, err)
		b := c.newBlock(blockTemplate{miner: chainAccount{pk: weak.pk, addr: weak.addr}}, proto.ProtobufBlockVersion,
			valid.GenSignature, hs)
		weak.signBlock(t, b)

		require.ErrorContains(t, c.apply(b), expectedValidatorErr, "height %d", height)
		require.Equal(t, height-1, c.height())
		_, err = c.sm.newestBlockVRF(&b.BlockHeader, height)
		require.ErrorContains(t, err, expectedStateErr, "height %d", height)
		_, err = c.sm.BlockVRF(&b.BlockHeader, height)
		require.ErrorContains(t, err, expectedStateErr, "height %d", height)

		require.NoError(t, c.apply(valid), "height %d", height)
		require.Equal(t, height, c.height())
		for _, blockVRF := range []func(*proto.BlockHeader, proto.Height) ([]byte, error){
			c.sm.newestBlockVRF, c.sm.BlockVRF,
		} {
			vrf, vrfErr := blockVRF(&valid.BlockHeader, height)
			require.NoError(t, vrfErr)
			require.Equal(t, hs, vrf)
		}
	}
}

// newChallengingBlock makes the next block of the challenger, which challenges a block of the other account. All its
// transactions are expected to be elided, the state hash of the block says so. The original block is valid except for
// its state hash. If changeOriginal functions are given, they change it before it is signed.
func newChallengingBlock(
	t *testing.T, c *fiChain, challenger chainAccount, challenged wkAccount, txs proto.Transactions,
	changeOriginal ...func(original *proto.Block),
) *proto.Block {
	wrongHash := crypto.MustFastHash([]byte("wrong state hash"))
	miner := challenger // There is no valid VRF proof for a weak key, so the proof of the challenger is used.
	if !crypto.IsWeakPublicKey(challenged.pk) {
		miner = chainAccount{sk: challenged.sk, pk: challenged.pk, addr: challenged.addr}
	}
	original := c.mineBlock(blockTemplate{miner: miner, transactions: txs, stateHash: &wrongHash})
	original.GeneratorPublicKey = challenged.pk
	for _, change := range changeOriginal {
		change(original)
	}
	challenged.signBlock(t, original)

	b := c.mineBlock(blockTemplate{miner: challenger, transactions: txs, challenged: &proto.ChallengedHeader{
		Timestamp:          original.Timestamp,
		NxtConsensus:       original.NxtConsensus,
		Features:           original.Features,
		GeneratorPublicKey: original.GeneratorPublicKey,
		RewardVote:         original.RewardVote,
		StateHash:          original.StateHash,
		BlockSignature:     original.BlockSignature,
		FinalizationVoting: original.FinalizationVoting,
	}})
	stateHash, err := c.sm.CreateNextSnapshotHash(b) // The hash without the transactions.
	require.NoError(t, err)
	hasher, err := newTxSnapshotHasherDefault()
	require.NoError(t, err)
	defer hasher.Release()
	elided := []proto.AtomicSnapshot{&proto.TransactionStatusSnapshot{Status: proto.TransactionElided}}
	for _, tx := range txs {
		txID, idErr := tx.GetID(proto.CustomNetScheme)
		require.NoError(t, idErr)
		stateHash, err = calculateTxSnapshotStateHash(hasher, txID, c.height()+1, stateHash, elided)
		require.NoError(t, err)
	}
	b.StateHash = &stateHash
	c.sign(b, challenger)
	return b
}

// TestWeakKeyOfChallengedHeader applies blocks with a challenged header, the generator of the challenged block has
// a weak key.
func TestWeakKeyOfChallengedHeader(t *testing.T) {
	const newFieldsHeight = 3 // The least height of a block with a challenged header.
	challenger := newChainAccount(t, "challenger")
	weak := newWeakAccount(t, "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b880")
	strong := newStrongAccount(t, "challenged")

	for _, tc := range []struct {
		name            string
		rideV6Activated bool
	}{
		{"before activation", false},
		{"after activation", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newFIChainWithOptions(t, fiChainOptions{
				configure: func(sets *settings.BlockchainSettings) {
					sets.LightNodeBlockFieldsAbsenceInterval = newFieldsHeight - 1
					if tc.rideV6Activated {
						sets.PreactivatedFeatures = append(sets.PreactivatedFeatures, int16(settings.RideV6))
					}
				},
				balances: map[proto.WavesAddress]uint64{
					challenger.addr: wkGeneratorBalance,
					weak.addr:       wkGeneratorBalance,
					strong.addr:     wkGeneratorBalance,
				},
			}, 1, settings.LightNode)
			require.NoError(t, c.apply(c.mine()))
			require.Equal(t, proto.Height(newFieldsHeight-1), c.height())
			activated, err := c.sm.IsActivated(int16(settings.RideV6))
			require.NoError(t, err)
			require.Equal(t, tc.rideV6Activated, activated)

			require.ErrorContains(t, c.apply(newChallengingBlock(t, c, challenger, weak, nil)), wkInvalidBlockSigErr)
			require.Equal(t, proto.Height(newFieldsHeight-1), c.height())
			require.NoError(t, c.apply(newChallengingBlock(t, c, challenger, strong, nil)))
			require.Equal(t, proto.Height(newFieldsHeight), c.height())
		})
	}
}

// TestChallengingBlockWithInvalidOriginalHeaderIsRejected checks that the consensus rules are applied to the original
// block of a challenge too. Only its state hash can be wrong.
func TestChallengingBlockWithInvalidOriginalHeaderIsRejected(t *testing.T) {
	const second = 1_000
	for _, tc := range []struct {
		name       string
		challenged func(c *cbChain) wkAccount
		change     func(c *cbChain, original *proto.Block)
		err        string
	}{
		{"VRF proof of another generator", nil, func(c *cbChain, original *proto.Block) {
			original.GenSignature = c.mineBlock(blockTemplate{miner: c.challenger}).GenSignature
		}, "invalid hit source"},
		{"timestamp before delay", nil, func(_ *cbChain, original *proto.Block) {
			original.Timestamp -= second
		}, "less than min valid timestamp"},
		{"base target", nil, func(_ *cbChain, original *proto.Block) {
			original.BaseTarget++
		}, "does not match calculated base target"},
		{"timestamp from future", nil, func(_ *cbChain, original *proto.Block) {
			original.Timestamp += 24 * 60 * 60 * second
		}, "block from future"},
		{"generating balance", func(c *cbChain) wkAccount { return c.victim }, nil, "invalid generating balance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCBChain(t)
			challenged := c.challenged
			if tc.challenged != nil {
				challenged = tc.challenged(c)
			}
			b := newChallengingBlock(t, c.fiChain, c.challenger, challenged, nil, func(original *proto.Block) {
				if tc.change != nil {
					tc.change(c, original)
				}
			})
			c.requireRejected(b, "invalid challenged block")
			c.requireRejected(b, tc.err)
			require.NoError(t, c.apply(newChallengingBlock(t, c.fiChain, c.challenger, c.challenged, nil)))
		})
	}
}
