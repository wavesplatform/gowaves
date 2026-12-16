package state

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

func TestBoostBalance(t *testing.T) {
	const maxInt64 = uint64(math.MaxInt64)
	for _, tc := range []struct {
		name      string
		balance   uint64
		work      int64
		totalWork int64
		expected  uint64
		fail      bool
	}{
		{name: "all the work", balance: 1000, work: 60, totalWork: 60, expected: 3000},
		{name: "a share of the work", balance: 1000, work: 1, totalWork: 4, expected: 1500},
		{name: "rounded down", balance: 10, work: 1, totalWork: 3, expected: 16},
		{name: "no work", balance: 1000, work: 0, totalWork: 10, expected: 1000},
		{name: "no total work", balance: 1000, work: 10, totalWork: 0, expected: 1000},
		{name: "no balance", balance: 0, work: 10, totalWork: 10, expected: 0},
		{name: "work is limited to the total", balance: 1000, work: 100, totalWork: 10, expected: 3000},
		{name: "overflow", balance: maxInt64, work: 1, totalWork: 1, fail: true},
		{name: "negative work", balance: 1000, work: -1, totalWork: 10, expected: 1000},
		{name: "negative total work", balance: 1000, work: 1, totalWork: -10, expected: 1000},
		{name: "128-bit product", balance: maxInt64 / 3, work: math.MaxInt64, totalWork: math.MaxInt64,
			expected: maxInt64 / 3 * 3},
		{name: "128-bit product of a small share", balance: maxInt64 / 2, work: math.MaxInt64 / 4,
			totalWork: math.MaxInt64, expected: 6917529027641081853},
		{name: "the largest result", balance: maxInt64 - 2, work: 1, totalWork: math.MaxInt64 - 2, expected: maxInt64},
		{name: "one above the largest result", balance: maxInt64 - 1, work: 1, totalWork: math.MaxInt64 - 1, fail: true},
		{name: "maximal balance without work", balance: maxInt64, work: 0, totalWork: 1, expected: maxInt64},
		{name: "boost rounded to zero", balance: 1, work: 1, totalWork: math.MaxInt64, expected: 1},
		{name: "balance out of int64", balance: math.MaxUint64, work: 1, totalWork: math.MaxInt64, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := boostBalance(tc.balance, tc.work, tc.totalWork)
			if tc.fail {
				require.ErrorContains(t, err, "work boost overflows int64")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, actual)
		})
	}
}

// recordingEntries keeps the keys of the entries read from the account data storage.
type recordingEntries struct {
	dataEntries
	keys []string
}

func (r *recordingEntries) newestEntryAtHeight(
	addr proto.WavesAddress, key string, height proto.Height,
) (proto.DataEntry, bool, error) {
	r.keys = append(r.keys, key)
	return r.dataEntries.newestEntryAtHeight(addr, key, height)
}

func (r *recordingEntries) entryAtHeight(
	addr proto.WavesAddress, key string, height proto.Height,
) (proto.DataEntry, bool, error) {
	r.keys = append(r.keys, key)
	return r.dataEntries.entryAtHeight(addr, key, height)
}

// firstBlockEntries reads the entries of the first block at any height. It is for the tests of the choice of the work
// period, where the state has only one block with all the entries.
type firstBlockEntries struct {
	dataEntries
}

func (e firstBlockEntries) newestEntryAtHeight(
	addr proto.WavesAddress, key string, _ proto.Height,
) (proto.DataEntry, bool, error) {
	return e.dataEntries.newestEntryAtHeight(addr, key, 1)
}

func (e firstBlockEntries) entryAtHeight(
	addr proto.WavesAddress, key string, _ proto.Height,
) (proto.DataEntry, bool, error) {
	return e.dataEntries.entryAtHeight(addr, key, 1)
}

const (
	workBoostTestPeriod           = 32
	workBoostTestFinalityHeight   = 10 // The periods are [10, 42], [43, 74], [75, 106].
	workBoostTestFirstPeriodStart = 10
	workBoostTestNextPeriodStart  = 43
	workBoostTestBalance          = 1000
)

type workBoostTestObjects struct {
	stor     *testStorageObjects
	entries  *recordingEntries
	boost    *workBoost
	registry proto.WavesAddress
	first    proto.WavesAddress
	second   proto.WavesAddress
}

func createWorkBoostTestObjects(t *testing.T) *workBoostTestObjects {
	registry := testGlobal.minerInfo.addr
	bs := settings.MustMainNetSettings()
	bs.GenerationPeriod = workBoostTestPeriod
	bs.HearthRegistryAddress = &registry
	stor := createStorageObjectsWithOptions(t, testStorageObjectsOptions{Settings: bs})
	stor.addBlock(t, blockID0)
	entries := &recordingEntries{dataEntries: firstBlockEntries{stor.entities.accountsDataStor}}
	return &workBoostTestObjects{
		stor:     stor,
		entries:  entries,
		boost:    newWorkBoost(stor.entities.features, entries, bs),
		registry: registry,
		first:    testGlobal.senderInfo.addr,
		second:   testGlobal.recipientInfo.addr,
	}
}

func (to *workBoostTestObjects) activate(t *testing.T, feature settings.Feature, height proto.Height) {
	err := to.stor.entities.features.activateFeature(int16(feature), &activatedFeaturesRecord{height}, blockID0)
	require.NoError(t, err)
}

func (to *workBoostTestObjects) approve(t *testing.T, feature settings.Feature, height proto.Height) {
	err := to.stor.entities.features.approveFeature(int16(feature), &approvedFeaturesRecord{height}, blockID0)
	require.NoError(t, err)
}

func (to *workBoostTestObjects) put(t *testing.T, addr proto.WavesAddress, entry proto.DataEntry) {
	require.NoError(t, to.stor.entities.accountsDataStor.appendEntry(addr, entry, blockID0))
}

// recordWork writes one unit of work of the first account and the total work of the period.
func (to *workBoostTestObjects) recordWork(
	t *testing.T, writer proto.WavesAddress, periodStart proto.Height, total int64,
) {
	to.put(t, writer, &proto.IntegerDataEntry{Key: fmt.Sprintf("work:%d:%s", periodStart, to.first), Value: 1})
	to.put(t, writer, &proto.IntegerDataEntry{Key: fmt.Sprintf("work:total:%d", periodStart), Value: total})
}

func (to *workBoostTestObjects) newestBoosted(t *testing.T, addr proto.WavesAddress, height proto.Height) uint64 {
	work, err := to.boost.newestWorkAt(height, nil)
	require.NoError(t, err)
	r, err := work.boost(addr.ID(), workBoostTestBalance)
	require.NoError(t, err)
	return r
}

func (to *workBoostTestObjects) boosted(t *testing.T, addr proto.WavesAddress, height proto.Height) uint64 {
	work, err := to.boost.workAt(height)
	require.NoError(t, err)
	r, err := work.boost(addr.ID(), workBoostTestBalance)
	require.NoError(t, err)
	return r
}

func TestWorkBoostPeriod(t *testing.T) {
	const (
		boostedByFirst = 2000 // 1/2 of the work.
		boostedByNext  = 1500 // 1/4 of the work.
		finality       = workBoostTestFinalityHeight
	)
	for _, tc := range []struct {
		name       string
		activation proto.Height
		height     proto.Height
		expected   uint64
	}{
		{"below the first period", finality, 8, workBoostTestBalance},
		{"before the first period", finality, 9, workBoostTestBalance},
		{"in the first period", finality, 20, workBoostTestBalance},
		{"one block before the end of the first period", finality, 41, workBoostTestBalance},
		{"end of the first period", finality, 42, boostedByFirst},
		{"start of the second period", finality, 43, boostedByFirst},
		{"one block before the end of the second period", finality, 73, boostedByFirst},
		{"end of the second period", finality, 74, boostedByNext},
		{"start of the third period", finality, 75, boostedByNext},
		{"two blocks before the activation", 50, 48, workBoostTestBalance},
		{"next block activates the feature", 50, 49, boostedByFirst},
		{"activation height", 50, 50, boostedByFirst},
		{"no work in the previous period", finality, 106, workBoostTestBalance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createWorkBoostTestObjects(t)
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
			to.activate(t, settings.ProvenInference, tc.activation)
			to.recordWork(t, to.registry, workBoostTestFirstPeriodStart, 2)
			to.recordWork(t, to.registry, workBoostTestNextPeriodStart, 4)
			assert.Equal(t, tc.expected, to.newestBoosted(t, to.first, tc.height), "newest")
			to.stor.flush(t)
			assert.Equal(t, tc.expected, to.newestBoosted(t, to.first, tc.height), "newest after flush")
			assert.Equal(t, tc.expected, to.boosted(t, to.first, tc.height), "stable")
		})
	}
}

// TestWorkBoostOfApprovedFeature checks that the boost starts at the height of the activation. The activation of
// a feature is recorded only when the next block is applied, but a balance for this block can be requested earlier.
func TestWorkBoostOfApprovedFeature(t *testing.T) {
	to := createWorkBoostTestObjects(t)
	window := to.stor.settings.ActivationWindowSize(1)
	finality := window
	to.activate(t, settings.DeterministicFinality, finality)
	to.approve(t, settings.ProvenInference, finality+workBoostTestPeriod+1)
	activation := finality + workBoostTestPeriod + 1 + window
	workPeriod, ok, err := previousGenerationPeriodStart(finality, activation, workBoostTestPeriod)
	require.NoError(t, err)
	require.True(t, ok)
	to.recordWork(t, to.registry, workPeriod, 2)
	to.stor.flush(t)
	assert.EqualValues(t, 1000, to.newestBoosted(t, to.first, activation-2))
	assert.EqualValues(t, 1000, to.boosted(t, to.first, activation-2))
	assert.EqualValues(t, 2000, to.newestBoosted(t, to.first, activation-1))
	assert.EqualValues(t, 2000, to.boosted(t, to.first, activation-1))
}

// TestWorkBoostOfApprovedFeatureWithoutFinality checks the heights before the activation of feature 27, when feature 25
// has neither its own activation nor the derived one. Such balances are requested to generate the next block.
func TestWorkBoostOfApprovedFeatureWithoutFinality(t *testing.T) {
	const approval = 1
	to := createWorkBoostTestObjects(t)
	to.approve(t, settings.ProvenInference, approval)
	activation := approval + to.stor.settings.ActivationWindowSize(approval)
	to.recordWork(t, to.registry, activation, 2)
	to.stor.flush(t)
	require.True(t, to.stor.entities.features.newestIsActivatedAtHeight(int16(settings.ProvenInference), activation))
	_, err := to.stor.entities.features.newestActivationHeight(int16(settings.DeterministicFinality))
	require.True(t, isNotFoundInHistoryOrDBErr(err), "unexpected error: %v", err)
	for _, height := range []proto.Height{activation - 2, activation - 1} {
		assert.EqualValues(t, workBoostTestBalance, to.newestBoosted(t, to.first, height), "newest at %d", height)
		assert.EqualValues(t, workBoostTestBalance, to.boosted(t, to.first, height), "stable at %d", height)
	}
}

// TestWorkBoostPeriodOfDerivedFinality checks that the generation periods of the boost start at the activation of
// feature 27, if feature 25 has no activation or a later one.
func TestWorkBoostPeriodOfDerivedFinality(t *testing.T) {
	for _, tc := range []struct {
		name string
		own  proto.Height // The own activation height of feature 25, zero if there is none.
	}{
		{"feature 27 alone", 0},
		{"feature 25 later", workBoostTestFinalityHeight + 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createWorkBoostTestObjects(t)
			if tc.own != 0 {
				to.activate(t, settings.DeterministicFinality, tc.own)
			}
			to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
			to.recordWork(t, to.registry, workBoostTestFirstPeriodStart, 2)
			to.recordWork(t, to.registry, workBoostTestNextPeriodStart, 4)
			to.stor.flush(t)
			for height, expected := range map[proto.Height]uint64{
				workBoostTestFinalityHeight - 1:   workBoostTestBalance,
				workBoostTestNextPeriodStart - 2:  workBoostTestBalance,
				workBoostTestNextPeriodStart - 1:  2000,
				workBoostTestNextPeriodStart + 30: 2000,
				workBoostTestNextPeriodStart + 31: 1500,
			} {
				assert.Equal(t, expected, to.newestBoosted(t, to.first, height), "newest at %d", height)
				assert.Equal(t, expected, to.boosted(t, to.first, height), "stable at %d", height)
			}
		})
	}
}

func TestWorkBoostReads(t *testing.T) {
	const height = workBoostTestNextPeriodStart
	for _, tc := range []struct {
		name     string
		prepare  func(t *testing.T, to *workBoostTestObjects)
		expected []string
	}{
		{"feature is not activated", func(t *testing.T, to *workBoostTestObjects) {
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
		}, nil},
		{"feature is activated later", func(t *testing.T, to *workBoostTestObjects) {
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
			to.activate(t, settings.ProvenInference, height+2)
		}, nil},
		{"feature starts the first generation period", func(t *testing.T, to *workBoostTestObjects) {
			to.activate(t, settings.ProvenInference, height)
		}, nil},
		{"no registry", func(t *testing.T, to *workBoostTestObjects) {
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
			to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
			to.stor.settings.HearthRegistryAddress = nil
		}, nil},
		{"active", func(t *testing.T, to *workBoostTestObjects) {
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
			to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
		}, []string{
			"work:total:10",
			"work:10:" + testGlobal.senderInfo.addr.String(),
			"work:10:" + testGlobal.recipientInfo.addr.String(),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createWorkBoostTestObjects(t)
			tc.prepare(t, to)
			to.recordWork(t, to.registry, workBoostTestFirstPeriodStart, 2)
			to.stor.flush(t)
			for name, workAt := range map[string]func(proto.Height) (periodWork, error){
				"newest": func(height proto.Height) (periodWork, error) {
					return to.boost.newestWorkAt(height, nil)
				},
				"stable": to.boost.workAt,
			} {
				to.entries.keys = nil
				work, err := workAt(height)
				require.NoError(t, err)
				// The total is read once for all generators.
				first, err := work.boost(to.first.ID(), workBoostTestBalance)
				require.NoError(t, err)
				second, err := work.boost(to.second.ID(), workBoostTestBalance)
				require.NoError(t, err)
				assert.Equal(t, tc.expected, to.entries.keys, name)
				if tc.expected == nil {
					assert.EqualValues(t, 1000, first, name)
				} else {
					assert.EqualValues(t, 2000, first, name)
				}
				assert.EqualValues(t, 1000, second, name)
			}
		})
	}
}

func TestWorkBoostEntries(t *testing.T) {
	const height = workBoostTestNextPeriodStart
	workKey := fmt.Sprintf("work:%d:%s", workBoostTestFirstPeriodStart, testGlobal.senderInfo.addr)
	totalKey := fmt.Sprintf("work:total:%d", workBoostTestFirstPeriodStart)
	for _, tc := range []struct {
		name     string
		entries  []proto.DataEntry
		expected uint64
	}{
		{"no entries", nil, 1000},
		{"both entries", []proto.DataEntry{
			&proto.IntegerDataEntry{Key: workKey, Value: 1}, &proto.IntegerDataEntry{Key: totalKey, Value: 4},
		}, 1500},
		{"no work", []proto.DataEntry{&proto.IntegerDataEntry{Key: totalKey, Value: 4}}, 1000},
		{"no total", []proto.DataEntry{&proto.IntegerDataEntry{Key: workKey, Value: 1}}, 1000},
		{"negative work", []proto.DataEntry{
			&proto.IntegerDataEntry{Key: workKey, Value: -1}, &proto.IntegerDataEntry{Key: totalKey, Value: 4},
		}, 1000},
		{"negative total", []proto.DataEntry{
			&proto.IntegerDataEntry{Key: workKey, Value: 1}, &proto.IntegerDataEntry{Key: totalKey, Value: -4},
		}, 1000},
		{"string work", []proto.DataEntry{
			&proto.StringDataEntry{Key: workKey, Value: "1"}, &proto.IntegerDataEntry{Key: totalKey, Value: 4},
		}, 1000},
		{"binary total", []proto.DataEntry{
			&proto.IntegerDataEntry{Key: workKey, Value: 1},
			&proto.BinaryDataEntry{Key: totalKey, Value: []byte{0, 0, 0, 0, 0, 0, 0, 4}},
		}, 1000},
		{"boolean total", []proto.DataEntry{
			&proto.IntegerDataEntry{Key: workKey, Value: 1}, &proto.BooleanDataEntry{Key: totalKey, Value: true},
		}, 1000},
		{"deleted work", []proto.DataEntry{
			&proto.DeleteDataEntry{Key: workKey}, &proto.IntegerDataEntry{Key: totalKey, Value: 4},
		}, 1000},
		{"deleted total", []proto.DataEntry{
			&proto.IntegerDataEntry{Key: workKey, Value: 1}, &proto.DeleteDataEntry{Key: totalKey},
		}, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := createWorkBoostTestObjects(t)
			to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
			to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
			// Entries of any other account are ignored.
			to.recordWork(t, to.second, workBoostTestFirstPeriodStart, 1)
			for _, e := range tc.entries {
				to.put(t, to.registry, e)
			}
			assert.Equal(t, tc.expected, to.newestBoosted(t, to.first, height), "newest")
			assert.EqualValues(t, 1000, to.boosted(t, to.first, height), "not flushed entries are not stable")
			to.stor.flush(t)
			assert.Equal(t, tc.expected, to.newestBoosted(t, to.first, height), "newest after flush")
			assert.Equal(t, tc.expected, to.boosted(t, to.first, height), "stable")
		})
	}
}

func TestWorkBoostOverflow(t *testing.T) {
	to := createWorkBoostTestObjects(t)
	to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
	to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
	to.recordWork(t, to.registry, workBoostTestFirstPeriodStart, 1)
	work, err := to.boost.newestWorkAt(workBoostTestNextPeriodStart, nil)
	require.NoError(t, err)
	_, err = work.boost(to.first.ID(), math.MaxInt64)
	require.ErrorContains(t, err, to.first.String())
	require.ErrorContains(t, err, "work boost overflows int64")
}

func TestEntryAtHeightOfUncertainEntries(t *testing.T) {
	to := createWorkBoostTestObjects(t)
	stor := to.stor.entities.accountsDataStor
	stable := &proto.IntegerDataEntry{Key: "key", Value: 1}
	to.put(t, to.registry, stable)
	to.stor.flush(t)
	for _, tc := range []struct {
		name  string
		entry proto.DataEntry
	}{
		{"integer", &proto.IntegerDataEntry{Key: "key", Value: 2}},
		{"another type", &proto.StringDataEntry{Key: "key", Value: "2"}},
		{"deleted", &proto.DeleteDataEntry{Key: "key"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer stor.dropUncertain()
			stor.appendEntryUncertain(to.registry, tc.entry)
			entry, ok, err := stor.newestEntryAtHeight(to.registry, "key", 1)
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, tc.entry, entry)
			entry, ok, err = stor.entryAtHeight(to.registry, "key", 1)
			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, stable, entry)
		})
	}
}

// TestEntryAtHeightErrors checks that an absent entry is not an error and that a failure to read an existing one is not
// taken for an absent entry.
func TestEntryAtHeightErrors(t *testing.T) {
	to := createWorkBoostTestObjects(t)
	stor := to.stor.entities.accountsDataStor
	to.put(t, to.registry, &proto.IntegerDataEntry{Key: "key", Value: 1})
	to.stor.flush(t)
	for name, entryAtHeight := range map[string]func(
		proto.WavesAddress, string, proto.Height,
	) (proto.DataEntry, bool, error){
		"newest": stor.newestEntryAtHeight,
		"stable": stor.entryAtHeight,
	} {
		t.Run(name, func(t *testing.T) {
			_, ok, err := entryAtHeight(to.registry, "key", 1)
			require.NoError(t, err)
			assert.True(t, ok)
			_, ok, err = entryAtHeight(to.registry, "another key", 1)
			require.NoError(t, err)
			assert.False(t, ok)
			_, ok, err = entryAtHeight(to.second, "key", 1) // The account has no entries at all.
			require.NoError(t, err)
			assert.False(t, ok)
			_, _, err = entryAtHeight(to.registry, "key", 100)
			require.ErrorContains(t, err, "failed to get block number at height 100")
		})
	}
	readErr := errors.New("read failure")
	_, _, err := absentEntry(readErr)
	require.ErrorIs(t, err, readErr)
}

// failingEntries fails to read the entry with the given key.
type failingEntries struct {
	dataEntries
	key string
	err error
}

func (e failingEntries) newestEntryAtHeight(
	addr proto.WavesAddress, key string, height proto.Height,
) (proto.DataEntry, bool, error) {
	if key == e.key {
		return nil, false, e.err
	}
	return e.dataEntries.newestEntryAtHeight(addr, key, height)
}

func (e failingEntries) entryAtHeight(
	addr proto.WavesAddress, key string, height proto.Height,
) (proto.DataEntry, bool, error) {
	if key == e.key {
		return nil, false, e.err
	}
	return e.dataEntries.entryAtHeight(addr, key, height)
}

// TestWorkBoostReadErrors checks that a failure to read the work is not taken for the absence of the work.
func TestWorkBoostReadErrors(t *testing.T) {
	const height = workBoostTestNextPeriodStart
	to := createWorkBoostTestObjects(t)
	to.activate(t, settings.DeterministicFinality, workBoostTestFinalityHeight)
	to.activate(t, settings.ProvenInference, workBoostTestFinalityHeight)
	to.recordWork(t, to.registry, workBoostTestFirstPeriodStart, 2)
	to.stor.flush(t)
	readErr := errors.New("read failure")
	boostWith := func(key string) *workBoost {
		entries := failingEntries{dataEntries: to.entries, key: key, err: readErr}
		return newWorkBoost(to.stor.entities.features, entries, to.stor.settings)
	}

	total := boostWith("work:total:10")
	_, err := total.newestWorkAt(height, nil)
	require.ErrorIs(t, err, readErr)
	_, err = total.workAt(height)
	require.ErrorIs(t, err, readErr)

	generator := boostWith("work:10:" + to.first.String())
	newest, err := generator.newestWorkAt(height, nil)
	require.NoError(t, err)
	stable, err := generator.workAt(height)
	require.NoError(t, err)
	for _, work := range []periodWork{newest, stable} {
		_, err = work.boost(to.first.ID(), workBoostTestBalance)
		require.ErrorIs(t, err, readErr)
		_, err = work.boost(to.second.ID(), workBoostTestBalance)
		require.NoError(t, err)
	}
}
