package state

import (
	"crypto/rand"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/crypto/bls"
	"github.com/wavesplatform/gowaves/pkg/proto"
)

func TestCommitmentsRecordRoundTrip(t *testing.T) {
	for i, test := range []int{
		1, 8, 16, 32, 64, 128, 256, 512, 1024,
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			rec := commitmentsRecord{Commitments: generateCommitments(t, test)}

			data, err := rec.marshalBinary()
			require.NoError(t, err)
			assert.NotNil(t, data)

			var decoded commitmentsRecord
			err = decoded.unmarshalBinary(data)
			require.NoError(t, err)
			assert.Equal(t, rec, decoded)
			for i, cm := range rec.Commitments {
				assert.Equal(t, cm.GeneratorPK, decoded.Commitments[i].GeneratorPK)
				assert.Equal(t, cm.EndorserPK, decoded.Commitments[i].EndorserPK)
			}
		})
	}
}

func BenchmarkCommitmentsRecordMarshalling(b *testing.B) {
	for _, n := range []int{
		1, 8, 16, 32, 64, 128, 256, 512, 1024,
	} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			rec := commitmentsRecord{Commitments: generateCommitments(b, n)}
			for b.Loop() {
				_, err := rec.marshalBinary()
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCommitmentsRecordUnmarshalling(b *testing.B) {
	for _, n := range []int{
		1, 8, 16, 32, 64, 128, 256, 512, 1024,
	} {
		b.Run(fmt.Sprintf("%d", n), func(b *testing.B) {
			rec := commitmentsRecord{Commitments: generateCommitments(b, n)}
			data, err := rec.marshalBinary()
			if err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				var decoded commitmentsRecord
				err = decoded.unmarshalBinary(data)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestCommitments_Exists(t *testing.T) {
	for i, test := range []struct {
		periodStart uint32
		n           int
	}{
		{periodStart: 1_000_000, n: 1},
		{periodStart: 2_000_000, n: 32},
		{periodStart: 3_000_000, n: 64},
		{periodStart: 4_000_000, n: 128},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			to := createStorageObjects(t, true)
			cms := generateCommitments(t, test.n+1)
			for j := range test.n {
				blockID := generateRandomBlockID(t)
				txID := generateRandomDigest(t)
				to.addBlock(t, blockID)
				err := to.entities.commitments.store(test.periodStart, cms[j].GeneratorPK, cms[j].EndorserPK, txID,
					blockID)
				require.NoError(t, err)

				// Check that all added commitments exist.
				for k := range j {
					ok, eErr := to.entities.commitments.newestExists(test.periodStart, cms[k].GeneratorPK,
						cms[k].EndorserPK)
					require.NoError(t, eErr)
					assert.True(t, ok)
				}

				// Check that non-existing commitment does not exist.
				ok, err := to.entities.commitments.newestExists(test.periodStart, cms[test.n].GeneratorPK,
					cms[test.n].EndorserPK)
				require.NoError(t, err)
				assert.False(t, ok)

				to.flush(t)

				// Check that all added commitments exist after flush.
				for k := range j {
					ex, eErr := to.entities.commitments.exists(test.periodStart, cms[k].GeneratorPK, cms[k].EndorserPK)
					require.NoError(t, eErr)
					assert.True(t, ex)
				}

				// Check that non-existing commitment does not exist after flush.
				ok, err = to.entities.commitments.exists(test.periodStart, cms[test.n].GeneratorPK,
					cms[test.n].EndorserPK)
				require.NoError(t, err)
				assert.False(t, ok)
			}
		})
	}
}

func TestCommitmentsBatch(t *testing.T) {
	for i, test := range []struct {
		periodStart uint32
		n           int
	}{
		{periodStart: 1_000_000, n: 1},
		{periodStart: 2_000_000, n: 32},
		{periodStart: 3_000_000, n: 64},
		{periodStart: 4_000_000, n: 128},
	} {
		t.Run(fmt.Sprintf("%d", i+1), func(t *testing.T) {
			to := createStorageObjects(t, true)
			cms := generateCommitments(t, test.n)
			for j := range test.n {
				blockID := generateRandomBlockID(t)
				txID := generateRandomDigest(t)
				to.addBlock(t, blockID)
				err := to.entities.commitments.store(test.periodStart, cms[j].GeneratorPK, cms[j].EndorserPK, txID,
					blockID)
				require.NoError(t, err)
			}
			// Unflushed size check.
			gs1, err := to.entities.commitments.newestGenerators(test.periodStart)
			require.NoError(t, err)
			assert.Equal(t, test.n, len(gs1))
			// Check after flush.
			to.flush(t)
			gs2, err := to.entities.commitments.newestGenerators(test.periodStart)
			require.NoError(t, err)
			assert.Equal(t, test.n, len(gs2))
		})
	}
}

func TestRepeatedUsageOfBLSKey(t *testing.T) {
	to := createStorageObjects(t, true)
	periodStart := uint32(1_000_000)
	cms := generateCommitments(t, 2)
	bID1 := generateRandomBlockID(t)
	txID1 := generateRandomDigest(t)
	to.addBlock(t, bID1)
	err := to.entities.commitments.store(periodStart, cms[0].GeneratorPK, cms[0].EndorserPK, txID1, bID1)
	require.NoError(t, err)

	// Check that the commitment exist.
	ok, err := to.entities.commitments.newestExists(periodStart, cms[0].GeneratorPK, cms[0].EndorserPK)
	require.NoError(t, err)
	assert.True(t, ok)

	// Check that a commitment with different generator and same endorser keys leads to the error.
	ok, err = to.entities.commitments.newestExists(periodStart, cms[1].GeneratorPK, cms[0].EndorserPK)
	assert.False(t, ok)
	assert.EqualError(t, err, "endorser public key is already used by another generator")

	// Flush and check again.
	to.flush(t)

	ok, err = to.entities.commitments.exists(periodStart, cms[0].GeneratorPK, cms[0].EndorserPK)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = to.entities.commitments.exists(periodStart, cms[1].GeneratorPK, cms[0].EndorserPK)
	assert.False(t, ok)
	assert.EqualError(t, err, "endorser public key is already used by another generator")
}

func generateCommitments(t testing.TB, n int) []commitmentItem {
	r := make([]commitmentItem, n)
	for i := range n {
		_, wpk, err := crypto.GenerateKeyPair(fmt.Appendf(nil, "WAVES_%d", i))
		require.NoError(t, err)
		bsk, err := bls.GenerateSecretKey(fmt.Appendf(nil, "BLS_%d", i))
		require.NoError(t, err)
		bpk, err := bsk.PublicKey()
		require.NoError(t, err)
		txID := generateRandomDigest(t)
		r[i] = commitmentItem{
			GeneratorPK:   wpk,
			EndorserPK:    bpk,
			TransactionID: txID,
		}
	}
	return r
}

func generateRandomBlockID(t testing.TB) proto.BlockID {
	var sig crypto.Signature
	_, err := rand.Read(sig[:])
	require.NoError(t, err)
	return proto.NewBlockIDFromSignature(sig)
}

func generateRandomDigest(t testing.TB) crypto.Digest {
	var d crypto.Digest
	_, err := rand.Read(d[:])
	require.NoError(t, err)
	return d
}

// TestCommitmentsNewestIsCommitted checks that the cached addresses of the committed generators follow the changes
// of the commitments record: commitments added to the period, other periods and a rollback.
func TestCommitmentsNewestIsCommitted(t *testing.T) {
	const (
		scheme      = proto.MainNetScheme
		periodStart = uint32(1_000_000)
		nextPeriod  = uint32(1_000_010)
		thirdPeriod = uint32(1_000_020)
	)
	to := createStorageObjects(t, true)
	cms := generateCommitments(t, 3)
	addrs := make([]proto.WavesAddress, len(cms))
	for i, cm := range cms {
		a, err := proto.NewAddressFromPublicKey(scheme, cm.GeneratorPK)
		require.NoError(t, err)
		addrs[i] = a
	}
	isCommitted := func(periodStart uint32, addr proto.WavesAddress) bool {
		ok, err := to.entities.commitments.newestIsCommitted(periodStart, addr, scheme)
		require.NoError(t, err)
		return ok
	}
	store := func(periodStart uint32, cm commitmentItem) proto.BlockID {
		blockID := generateRandomBlockID(t)
		to.addBlock(t, blockID)
		err := to.entities.commitments.store(periodStart, cm.GeneratorPK, cm.EndorserPK, generateRandomDigest(t),
			blockID)
		require.NoError(t, err)
		to.flush(t)
		return blockID
	}

	assert.False(t, isCommitted(periodStart, addrs[0]), "no commitments")

	firstBlock := store(periodStart, cms[0])
	assert.True(t, isCommitted(periodStart, addrs[0]))
	assert.False(t, isCommitted(periodStart, addrs[1]))

	store(periodStart, cms[1])
	assert.True(t, isCommitted(periodStart, addrs[0]))
	assert.True(t, isCommitted(periodStart, addrs[1]), "a commitment added after the addresses were cached")
	assert.False(t, isCommitted(periodStart, addrs[2]))

	store(nextPeriod, cms[2])
	store(thirdPeriod, cms[1])
	assert.True(t, isCommitted(nextPeriod, addrs[2]))
	assert.False(t, isCommitted(nextPeriod, addrs[0]))
	assert.True(t, isCommitted(thirdPeriod, addrs[1]), "more periods than cached")
	assert.False(t, isCommitted(thirdPeriod, addrs[2]))
	assert.True(t, isCommitted(periodStart, addrs[1]), "an evicted period")

	to.fullRollbackBlockClearCache(t, firstBlock)
	assert.True(t, isCommitted(periodStart, addrs[0]))
	assert.False(t, isCommitted(periodStart, addrs[1]), "a commitment removed by the rollback")
	assert.False(t, isCommitted(nextPeriod, addrs[2]), "a period removed by the rollback")
}

// TestCommitmentsNewestIsCommittedReset checks that the cached addresses of the committed generators follow
// the commitments of the block being applied and are dropped together with them on reset.
func TestCommitmentsNewestIsCommittedReset(t *testing.T) {
	const (
		scheme      = proto.MainNetScheme
		periodStart = uint32(1_000_000)
	)
	to := createStorageObjects(t, true)
	cms := generateCommitments(t, 2)
	addrs := make([]proto.WavesAddress, len(cms))
	for i, cm := range cms {
		a, err := proto.NewAddressFromPublicKey(scheme, cm.GeneratorPK)
		require.NoError(t, err)
		addrs[i] = a
	}
	isCommitted := func(addr proto.WavesAddress) bool {
		ok, err := to.entities.commitments.newestIsCommitted(periodStart, addr, scheme)
		require.NoError(t, err)
		return ok
	}
	store := func(cm commitmentItem, blockID proto.BlockID) {
		err := to.entities.commitments.store(periodStart, cm.GeneratorPK, cm.EndorserPK, generateRandomDigest(t),
			blockID)
		require.NoError(t, err)
	}

	firstBlock := generateRandomBlockID(t)
	to.addBlock(t, firstBlock)
	store(cms[0], firstBlock)
	to.flush(t)
	assert.True(t, isCommitted(addrs[0]))
	assert.False(t, isCommitted(addrs[1]))

	secondBlock := generateRandomBlockID(t)
	to.addBlock(t, secondBlock)
	store(cms[1], secondBlock)
	assert.True(t, isCommitted(addrs[1]), "a commitment of the block being applied")

	to.entities.reset()
	assert.True(t, isCommitted(addrs[0]))
	assert.False(t, isCommitted(addrs[1]), "a commitment discarded by reset")
}
