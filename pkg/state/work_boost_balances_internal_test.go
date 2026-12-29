package state

import (
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	wbChainPeriodEnd = proto.Height(33) // The feature is activated at height 1, the periods are [1, 33], [34, 65].
	wbChainWaves     = uint64(proto.PriceConstant)
)

// wbAccount is an account of wbChain with its keys.
type wbAccount struct {
	pk    crypto.PublicKey
	blsSK bls.SecretKey
	blsPK bls.PublicKey
	addr  proto.WavesAddress
}

func newWBAccount(t *testing.T, name string) wbAccount {
	_, pk, err := crypto.GenerateKeyPair([]byte(name))
	require.NoError(t, err)
	blsSK, err := bls.GenerateSecretKey(fmt.Appendf(nil, "work boost BLS key of %s", name))
	require.NoError(t, err)
	blsPK, err := blsSK.PublicKey()
	require.NoError(t, err)
	addr, err := proto.NewAddressFromPublicKey(proto.MainNetScheme, pk)
	require.NoError(t, err)
	return wbAccount{pk: pk, blsSK: blsSK, blsPK: blsPK, addr: addr}
}

// wbChain applies blocks without transactions to the state with Work Boost active from the first block.
// The balances of the accounts never change, so their generating balances without the boost are the initial ones.
type wbChain struct {
	t        *testing.T
	stor     *testStorageObjects
	registry wbAccount
	impostor wbAccount
	first    wbAccount // 1000 WAVES.
	second   wbAccount // 2000 WAVES.
	third    wbAccount // 1000 WAVES.
	small    wbAccount // 400 WAVES, less than the minimal generating balance even with the double balance.
}

func wbChainSettings(t *testing.T) *settings.BlockchainSettings {
	registry := newWBAccount(t, "registry").addr
	bs := settings.MustMainNetSettings()
	bs.GenerationPeriod = workBoostTestPeriod
	bs.HearthRegistryAddress = &registry
	return bs
}

func newWBChain(t *testing.T, stor *testStorageObjects) *wbChain {
	return newWBChainWithActivation(t, stor, 1)
}

// newWBChainWithActivation creates the chain where Deterministic Finality is active from the first block and
// Proven Inference, which switches on Work Boost, from the given height.
func newWBChainWithActivation(
	t *testing.T, stor *testStorageObjects, provenInferenceHeight proto.Height,
) *wbChain {
	stor.rw.setProtobufActivated()
	c := &wbChain{
		t:        t,
		stor:     stor,
		registry: newWBAccount(t, "registry"),
		impostor: newWBAccount(t, "impostor"),
		first:    newWBAccount(t, "first"),
		second:   newWBAccount(t, "second"),
		third:    newWBAccount(t, "third"),
		small:    newWBAccount(t, "small"),
	}
	c.addBlock(func(id proto.BlockID) {
		for _, f := range []settings.Feature{settings.SmallerMinimalGeneratingBalance, settings.DeterministicFinality} {
			stor.activateFeatureWithBlock(t, int16(f), id)
		}
		r := &activatedFeaturesRecord{activationHeight: provenInferenceHeight}
		require.NoError(t, stor.entities.features.activateFeature(int16(settings.ProvenInference), r, id))
		for addr, waves := range map[proto.WavesAddress]uint64{
			c.registry.addr: 10, c.impostor.addr: 10,
			c.first.addr: 1000, c.second.addr: 2000, c.third.addr: 1000, c.small.addr: 400,
		} {
			stor.setWavesBalance(t, addr, balanceProfile{Balance: waves * wbChainWaves}, id)
		}
	})
	return c
}

// addUnflushedBlock applies a block and leaves its changes in memory.
func (c *wbChain) addUnflushedBlock(f func(id proto.BlockID)) proto.BlockID {
	var d crypto.Digest
	copy(d[:], genRandBlockID(c.t).Bytes())
	id := proto.NewBlockIDFromDigest(d) // Blocks after protobuf activation have digest IDs.
	c.stor.prepareAndStartBlock(c.t, id)
	if f != nil {
		f(id)
	}
	c.stor.finishBlock(c.t, id)
	return id
}

func (c *wbChain) addBlock(f func(id proto.BlockID)) proto.BlockID {
	id := c.addUnflushedBlock(f)
	c.stor.flush(c.t)
	return id
}

func (c *wbChain) advanceTo(height proto.Height) {
	for c.stor.rw.recentHeight() < height {
		c.addBlock(nil)
	}
}

type wbWork struct {
	generator wbAccount
	amount    int64
}

// putWork writes the entries that the registry writes for the first generation period.
func (c *wbChain) putWork(id proto.BlockID, writer wbAccount, works ...wbWork) {
	total := int64(0)
	for _, w := range works {
		total += w.amount
		c.putEntry(id, writer, fmt.Sprintf("work:1:%s", w.generator.addr), w.amount)
	}
	c.putEntry(id, writer, "work:total:1", total)
}

func (c *wbChain) putEntry(id proto.BlockID, writer wbAccount, key string, value int64) {
	entry := &proto.IntegerDataEntry{Key: key, Value: value}
	require.NoError(c.t, c.stor.entities.accountsDataStor.appendEntry(writer.addr, entry, id))
}

func (c *wbChain) recordWork(writer wbAccount, works ...wbWork) proto.BlockID {
	return c.addBlock(func(id proto.BlockID) { c.putWork(id, writer, works...) })
}

func (c *wbChain) stable(a wbAccount, height proto.Height) uint64 {
	gb, err := c.stor.entities.balances.generatingBalance(a.addr.ID(), height)
	require.NoError(c.t, err)
	return gb
}

func (c *wbChain) newest(a wbAccount, height proto.Height) uint64 {
	gb, err := c.stor.entities.balances.newestGeneratingBalance(a.addr.ID(), height)
	require.NoError(c.t, err)
	return gb
}

func (c *wbChain) assertBalance(expectedWaves uint64, a wbAccount, height proto.Height) {
	c.t.Helper()
	assert.Equal(c.t, expectedWaves*wbChainWaves, c.stable(a, height), "stable")
	assert.Equal(c.t, expectedWaves*wbChainWaves, c.newest(a, height), "newest")
}

// TestWorkBoostOfGeneratingBalances ports the test "splits the boost by each generator's share and reads only
// the registry's entries" of Scala WorkBoostTest.
func TestWorkBoostOfGeneratingBalances(t *testing.T) {
	state, stor := createMockStateManager(t, wbChainSettings(t))
	c := newWBChain(t, stor)
	beforeWork := c.recordWork(c.impostor, wbWork{c.first, 3}, wbWork{c.second, 3}) // Height 2.
	c.recordWork(c.registry, wbWork{c.first, 1}, wbWork{c.second, 3})               // Height 3.

	c.assertBalance(1000, c.first, 3)
	c.advanceTo(wbChainPeriodEnd - 1)
	c.assertBalance(1000, c.first, wbChainPeriodEnd-1)
	c.advanceTo(wbChainPeriodEnd)
	c.assertBalance(1500, c.first, wbChainPeriodEnd)
	c.assertBalance(5000, c.second, wbChainPeriodEnd)
	c.assertBalance(10, c.impostor, wbChainPeriodEnd)
	c.assertBalance(400, c.small, wbChainPeriodEnd)
	// A balance read at an earlier height uses the work period of the block that followed it.
	c.assertBalance(1000, c.first, 2)

	// The same balances are visible through the state API.
	gb, err := state.GeneratingBalance(proto.NewRecipientFromAddress(c.second.addr), wbChainPeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, 5000*wbChainWaves, gb)
	full, err := state.FullWavesBalance(proto.NewRecipientFromAddress(c.first.addr))
	require.NoError(t, err)
	assert.Equal(t, 1500*wbChainWaves, full.Generating)
	assert.Equal(t, 1000*wbChainWaves, full.Effective)
	assert.Equal(t, 1000*wbChainWaves, full.Regular)
	miner, err := state.NewestMinerGeneratingBalance(
		&proto.BlockHeader{GeneratorPublicKey: c.first.pk}, wbChainPeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, 1500*wbChainWaves, miner)

	c.stor.fullRollbackBlockClearCache(t, beforeWork)
	require.EqualValues(t, 2, c.stor.rw.recentHeight())
	c.advanceTo(wbChainPeriodEnd)
	c.assertBalance(1000, c.first, wbChainPeriodEnd)
	c.assertBalance(2000, c.second, wbChainPeriodEnd)
}

// TestWorkBoostIgnoredBeforeProvenInference ports the test "ignores recorded work when only feature 25 is active"
// of Scala WorkBoostTest: feature 27 is activated at height 100.
func TestWorkBoostIgnoredBeforeProvenInference(t *testing.T) {
	const activationHeight = 100
	stor := createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: wbChainSettings(t)})
	c := newWBChainWithActivation(t, stor, activationHeight)
	c.recordWork(c.registry, wbWork{c.first, 1})
	c.advanceTo(wbChainPeriodEnd)
	require.Less(t, wbChainPeriodEnd, proto.Height(activationHeight))
	c.assertBalance(1000, c.first, wbChainPeriodEnd)
}

// TestWorkBoostInVotingFinalization checks that the weights of the endorsers are boosted.
func TestWorkBoostInVotingFinalization(t *testing.T) {
	for _, tc := range []struct {
		name      string
		work      []wbWork
		finalized bool
	}{
		{"without work", nil, false},
		{"with work", []wbWork{{newWBAccount(t, "second"), 1}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, stor := createMockStateManager(t, wbChainSettings(t))
			c := newWBChain(t, stor)
			c.recordWork(c.registry, tc.work...)
			c.advanceTo(wbChainPeriodEnd)
			// 2000 + 10 of 3410 WAVES without the boost, 6000 + 10 of 7410 WAVES with it.
			finalized, err := state.CalculateVotingFinalization(
				[]proto.WavesAddress{c.second.addr}, c.impostor.addr, wbChainPeriodEnd,
				[]proto.WavesAddress{c.first.addr, c.second.addr, c.small.addr, c.impostor.addr})
			require.NoError(t, err)
			assert.Equal(t, tc.finalized, finalized)
		})
	}
}

// TestWorkBoostOfUnflushedEntries checks that the newest balances see the work of the last block before it is flushed
// and that the stable ones, which are given to the API, don't. The balances at the previous height don't change.
func TestWorkBoostOfUnflushedEntries(t *testing.T) {
	c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: wbChainSettings(t)}))
	c.advanceTo(wbChainPeriodEnd - 1)
	c.addUnflushedBlock(func(id proto.BlockID) { c.putWork(id, c.registry, wbWork{c.first, 1}) })
	assert.Equal(t, 3000*wbChainWaves, c.newest(c.first, wbChainPeriodEnd))
	c.stor.flush(t)
	c.assertBalance(3000, c.first, wbChainPeriodEnd)

	c.addUnflushedBlock(func(id proto.BlockID) { c.putWork(id, c.registry, wbWork{c.first, 1}, wbWork{c.second, 1}) })
	assert.Equal(t, 2000*wbChainWaves, c.newest(c.first, wbChainPeriodEnd+1))
	c.assertBalance(3000, c.first, wbChainPeriodEnd)
	c.stor.flush(t)
	c.assertBalance(2000, c.first, wbChainPeriodEnd+1)
	c.assertBalance(3000, c.first, wbChainPeriodEnd)
}

// TestWorkBoostOfEntriesAddedLater checks that the first entries of the period don't change the balances at the heights
// before them.
func TestWorkBoostOfEntriesAddedLater(t *testing.T) {
	c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: wbChainSettings(t)}))
	c.advanceTo(wbChainPeriodEnd)
	c.addUnflushedBlock(func(id proto.BlockID) { c.putWork(id, c.registry, wbWork{c.first, 1}) })
	assert.Equal(t, 1000*wbChainWaves, c.newest(c.first, wbChainPeriodEnd))
	assert.Equal(t, 3000*wbChainWaves, c.newest(c.first, wbChainPeriodEnd+1))
	c.stor.flush(t)
	c.assertBalance(1000, c.first, wbChainPeriodEnd)
	c.assertBalance(3000, c.first, wbChainPeriodEnd+1)
}

func TestGeneratingBalanceWithoutBoost(t *testing.T) {
	c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: wbChainSettings(t)}))
	c.recordWork(c.registry, wbWork{c.first, 1})
	c.advanceTo(wbChainPeriodEnd)
	gb, err := c.stor.entities.balances.newestGeneratingBalanceWithoutBoost(c.first.addr.ID(), wbChainPeriodEnd)
	require.NoError(t, err)
	assert.Equal(t, 1000*wbChainWaves, gb)
	c.assertBalance(3000, c.first, wbChainPeriodEnd)
}

func TestWorkBoostOfChallengedGenerator(t *testing.T) {
	c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: wbChainSettings(t)}))
	c.recordWork(c.registry, wbWork{c.first, 1}, wbWork{c.second, 1})
	c.advanceTo(wbChainPeriodEnd - 1)
	c.addBlock(func(id proto.BlockID) {
		err := c.stor.entities.balances.storeChallenge(c.first.addr.ID(), c.second.addr.ID(), wbChainPeriodEnd, id)
		require.NoError(t, err)
	})
	c.assertBalance(2000, c.first, wbChainPeriodEnd)
	c.assertBalance(0, c.second, wbChainPeriodEnd)
}

// commit stores the commitments of the generators to the second generation period.
func (c *wbChain) commit(generators ...wbAccount) {
	c.addBlock(func(id proto.BlockID) {
		for _, g := range generators {
			err := c.stor.entities.commitments.store(
				uint32(wbChainPeriodEnd+1), g.pk, g.blsPK, generateRandomDigest(c.t), id)
			require.NoError(c.t, err)
		}
	})
}

// addGeneratedBlock applies a block made by the generator and updates the generator set at its start.
// The changes are left in memory, because a flush drops the calculated state hashes.
func (c *wbChain) addGeneratedBlock(g wbAccount) proto.BlockID {
	blockchainHeight := c.stor.rw.recentHeight()
	ts := c.stor.settings.MinimalGeneratingBalanceCheckAfterTime + 1
	return c.addUnflushedBlock(func(id proto.BlockID) {
		require.NoError(c.t, c.stor.entities.generators.initialize(blockchainHeight, id, g.pk, ts))
	})
}

func (c *wbChain) generatorBalances(height proto.Height) []uint64 {
	rec, err := c.stor.entities.generators.generators(height)
	require.NoError(c.t, err)
	r := make([]uint64, len(rec.Generators))
	for i, g := range rec.Generators {
		r[i] = g.Balance / wbChainWaves
	}
	return r
}

// TestWorkBoostOfGeneratorSet checks both ways to build the generator set: from the commitments in the first block
// of a period and from the set of the previous block in the following ones.
func TestWorkBoostOfGeneratorSet(t *testing.T) {
	const (
		firstBlock  = wbChainPeriodEnd + 1
		secondBlock = wbChainPeriodEnd + 2
	)
	hashOf := func(waves ...uint64) crypto.Digest {
		var buf []byte
		for _, w := range waves {
			buf = binary.BigEndian.AppendUint64(buf, w*wbChainWaves)
		}
		return crypto.MustFastHash(buf)
	}
	first, second, small := newWBAccount(t, "first"), newWBAccount(t, "second"), newWBAccount(t, "small")
	for _, tc := range []struct {
		name     string
		work     []wbWork
		expected []uint64
		hash     crypto.Digest
	}{
		// The balance of the small generator is less than the minimal one and is not included in the hash.
		{"no work", nil, []uint64{1000, 2000, 0}, hashOf(1000, 2000)},
		{"not enough work", []wbWork{{first, 1}, {second, 2}, {small, 1}}, []uint64{1500, 4000, 0}, hashOf(1500, 4000)},
		{"only the boost exceeds the minimal balance", []wbWork{{small, 1}}, []uint64{1000, 2000, 1200},
			hashOf(1000, 2000, 1200)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bs := wbChainSettings(t)
			c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{
				Amend: true, Settings: bs, CalculateHashes: true,
			}))
			entries := &recordingEntries{dataEntries: c.stor.entities.accountsDataStor}
			c.stor.entities.balances.workBoost = newWorkBoost(c.stor.entities.features, entries, bs)
			c.commit(first, second, small)
			c.recordWork(c.registry, tc.work...)
			c.advanceTo(wbChainPeriodEnd)

			for _, height := range []proto.Height{firstBlock, secondBlock} {
				entries.keys = nil
				id := c.addGeneratedBlock(first)
				require.Equal(t, height, c.stor.rw.recentHeight())
				assert.Equal(t, tc.expected, c.generatorBalances(height))
				expectedKeys := []string{"work:total:1"} // The total is read once for the whole set.
				if len(tc.work) != 0 {
					for _, g := range []wbAccount{first, second, small} {
						expectedKeys = append(expectedKeys, "work:1:"+g.addr.String())
					}
				}
				assert.Equal(t, expectedKeys, entries.keys)
				require.NoError(t, c.stor.entities.generators.prepareHashes())
				assert.Equal(t, tc.hash, c.stor.entities.generators.hasher.stateHashAt(id))
				c.stor.flush(t)
			}
		})
	}
}

// TestWorkBoostOfGeneratorSetAfterChangeOfWork checks that the generator set of a block uses the work recorded before
// the block, so the changes made by the block are visible only in the set of the next one.
func TestWorkBoostOfGeneratorSetAfterChangeOfWork(t *testing.T) {
	c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{
		Amend: true, Settings: wbChainSettings(t),
	}))
	c.commit(c.first, c.second)
	c.recordWork(c.registry, wbWork{c.first, 1}, wbWork{c.second, 3})
	c.advanceTo(wbChainPeriodEnd)
	for _, tc := range []struct {
		work     []wbWork // Recorded by the block after its generator set is made.
		expected []uint64
	}{
		{[]wbWork{{c.first, 1}, {c.second, 1}}, []uint64{1500, 5000}},
		{[]wbWork{{c.first, 1}, {c.second, 0}}, []uint64{2000, 4000}},
		{nil, []uint64{3000, 2000}},
	} {
		blockchainHeight := c.stor.rw.recentHeight()
		ts := c.stor.settings.MinimalGeneratingBalanceCheckAfterTime + 1
		c.addBlock(func(id proto.BlockID) {
			require.NoError(t, c.stor.entities.generators.initialize(blockchainHeight, id, c.first.pk, ts))
			if tc.work != nil {
				c.putWork(id, c.registry, tc.work...)
			}
		})
		assert.Equal(t, tc.expected, c.generatorBalances(blockchainHeight+1), "height %d", blockchainHeight+1)
	}
}

// TestWorkBoostNotReadWithoutRegistry checks that the update of the generator set reads no entries if the registry
// address is not set.
func TestWorkBoostNotReadWithoutRegistry(t *testing.T) {
	bs := wbChainSettings(t)
	bs.HearthRegistryAddress = nil
	c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: bs}))
	entries := &recordingEntries{dataEntries: c.stor.entities.accountsDataStor}
	c.stor.entities.balances.workBoost = newWorkBoost(c.stor.entities.features, entries, bs)
	c.commit(c.first, c.second)
	c.recordWork(c.registry, wbWork{c.first, 1})
	c.advanceTo(wbChainPeriodEnd)
	c.addGeneratedBlock(c.first)
	assert.Equal(t, []uint64{1000, 2000}, c.generatorBalances(wbChainPeriodEnd+1))
	c.assertBalance(1000, c.first, wbChainPeriodEnd)
	assert.Empty(t, entries.keys)
}

// TestWorkBoostOfEndorsementWeights checks that a block is finalized by the boosted balances of its endorsers.
// The first generator makes the block, the third one endorses its parent and the second one is silent. Without
// the boost the voters have only a half of the total balance.
func TestWorkBoostOfEndorsementWeights(t *testing.T) {
	const (
		parentHeight    = wbChainPeriodEnd
		votingHeight    = wbChainPeriodEnd + 1
		finalizedHeight = proto.Height(1)
	)
	for _, tc := range []struct {
		name      string
		workers   []string
		voters    uint64
		total     uint64
		finalized bool
	}{
		{"no work", nil, 2000, 4000, false},
		{"work of the endorser", []string{"third"}, 4000, 6000, true},
		{"work of the block generator", []string{"first"}, 4000, 6000, true},
		{"work of the silent generator", []string{"second"}, 2000, 8000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newWBChain(t, createStorageObjectsWithOptions(t, testStorageObjectsOptions{
				Amend: true, Settings: wbChainSettings(t),
			}))
			c.commit(c.first, c.second, c.third)
			var works []wbWork
			for _, w := range tc.workers {
				works = append(works, wbWork{newWBAccount(t, w), 1})
			}
			c.recordWork(c.registry, works...)
			c.advanceTo(parentHeight - 1)
			parentID := c.addBlock(nil)
			blockID := c.addGeneratedBlock(c.first)

			f := newFinalizer(c.stor.entities.generators, c.stor.entities.finality, c.stor.entities.features)
			total, err := f.generators.totalGenerationBalance(votingHeight)
			require.NoError(t, err)
			assert.Equal(t, tc.total*wbChainWaves, total)
			endorsers := []uint32{2}
			_, weight, err := f.collectEndorsers(endorsers, 0, votingHeight)
			require.NoError(t, err)
			_, blockGenerator, err := f.generators.blockGenerator(votingHeight)
			require.NoError(t, err)
			assert.Equal(t, tc.voters*wbChainWaves, weight+blockGenerator.Balance)

			msg, err := f.finality.buildRemoteEndorsementMessage(finalizedHeight, parentID)
			require.NoError(t, err)
			data, err := msg.Bytes()
			require.NoError(t, err)
			sig, err := bls.Sign(c.third.blsSK, data)
			require.NoError(t, err)
			voting := proto.FinalizationVoting{
				EndorserIndexes:                endorsers,
				FinalizedBlockHeight:           finalizedHeight,
				AggregatedEndorsementSignature: &sig,
			}
			header := &proto.BlockHeader{Version: proto.ProtobufBlockVersion, ID: blockID, Parent: parentID}
			require.NoError(t, f.processBlockFinalization(voting, header, votingHeight))
			_, err = f.finality.newestRecord()
			if tc.finalized {
				assert.NoError(t, err, "the parent block must be pending finalization")
			} else {
				assert.ErrorIs(t, err, ErrNoFinalizationHistory)
			}
		})
	}
}
