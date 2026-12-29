package state

import (
	"errors"
	"fmt"
	"math"
	"math/bits"

	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/types"
)

// maxWorkBoost is the number of its balances that a generator with all the work gets on top of its balance.
const maxWorkBoost = 2

var errWorkBoostOverflow = errors.New("work boost overflows int64")

// boostBalance increases the balance by the generator's share of the work:
// balance + balance * maxWorkBoost * work / totalWork, the boost is rounded down.
// The work is limited to the total, so the result never exceeds (1 + maxWorkBoost) balances.
// The balance is not changed if any of the arguments is not positive.
func boostBalance(balance uint64, work, totalWork int64) (uint64, error) {
	if balance == 0 || work <= 0 || totalWork <= 0 {
		return balance, nil
	}
	if balance > math.MaxInt64 {
		return 0, fmt.Errorf("%w: balance=%d, work=%d, totalWork=%d", errWorkBoostOverflow, balance, work, totalWork)
	}
	w, total := uint64(min(work, totalWork)), uint64(totalWork) // Both are positive.
	// The quotient is at most 2*balance, so it fits uint64 and the division never panics.
	hi, lo := bits.Mul64(balance, maxWorkBoost*w)
	bonus, _ := bits.Div64(hi, lo, total)
	if bonus > math.MaxInt64-balance {
		return 0, fmt.Errorf("%w: balance=%d, work=%d, totalWork=%d", errWorkBoostOverflow, balance, work, totalWork)
	}
	return balance + bonus, nil
}

func workKey(periodStart proto.Height, generator proto.WavesAddress) string {
	return fmt.Sprintf("work:%d:%s", periodStart, generator.String())
}

func totalWorkKey(periodStart proto.Height) string {
	return fmt.Sprintf("work:total:%d", periodStart)
}

// dataEntries gives access to data entries of accounts.
// They return the entry as it was after the block at the given height, later changes don't count.
// The result is not ok if there was no entry. For a deleted entry the result is *proto.DeleteDataEntry.
type dataEntries interface {
	newestEntryAtHeight(addr proto.WavesAddress, key string, height proto.Height) (proto.DataEntry, bool, error)
	entryAtHeight(addr proto.WavesAddress, key string, height proto.Height) (proto.DataEntry, bool, error)
}

type dataEntryGetter func(addr proto.WavesAddress, key string) (proto.DataEntry, bool, error)

// integerValue returns the value of the integer entry or 0 if there is no entry or if the entry has another type, a
// deleted entry has its own type too. There is no need to tell an absent entry from a zero one: no work, no boost.
func (get dataEntryGetter) integerValue(addr proto.WavesAddress, key string) (int64, error) {
	entry, ok, err := get(addr, key)
	if err != nil || !ok {
		return 0, err
	}
	intEntry, ok := entry.(*proto.IntegerDataEntry)
	if !ok {
		return 0, nil
	}
	return intEntry.Value, nil
}

// workBoost looks up the work that the registry recorded for generation periods (feature ProvenInference).
type workBoost struct {
	features featuresState
	entries  dataEntries
	settings *settings.BlockchainSettings
}

func newWorkBoost(features featuresState, entries dataEntries, sets *settings.BlockchainSettings) *workBoost {
	return &workBoost{features: features, entries: entries, settings: sets}
}

// newestWorkAt returns the work that boosts the balances read at the given height, i.e. the balances used for the block
// at height+1. This is the work of the generation period before the period of that block.
// The entries are read as they were at the given height, because block headers are validated after the blocks are
// applied: neither the block at height+1 nor the blocks after it change its generating balance.
// It takes into account the not yet flushed changes. The entries changed by the running script replace the entries of
// the state, changed is nil if there is no script.
func (b *workBoost) newestWorkAt(height proto.Height, changed types.ChangedDataEntryGetter) (periodWork, error) {
	getEntry := func(addr proto.WavesAddress, key string) (proto.DataEntry, bool, error) {
		if changed != nil {
			if entry, ok := changed(addr, key); ok {
				return entry, true, nil // Hides the entry of the state even if it has another type.
			}
		}
		return b.entries.newestEntryAtHeight(addr, key, height)
	}
	return b.work(height, b.features.newestIsActivatedAtHeight, b.features.newestActivationHeight, getEntry)
}

// workAt does the same as newestWorkAt, but according to the flushed state.
func (b *workBoost) workAt(height proto.Height) (periodWork, error) {
	getEntry := func(addr proto.WavesAddress, key string) (proto.DataEntry, bool, error) {
		return b.entries.entryAtHeight(addr, key, height)
	}
	return b.work(height, b.features.isActivatedAtHeight, b.features.activationHeight, getEntry)
}

func (b *workBoost) work(
	height proto.Height,
	isActivatedAtHeight func(featureID int16, height uint64) bool,
	activationHeight func(featureID int16) (uint64, error),
	getEntry dataEntryGetter,
) (periodWork, error) {
	registry := b.settings.HearthRegistryAddress
	if registry == nil { // Checked first to not read anything from the state.
		return periodWork{}, nil
	}
	blockHeight := height + 1
	if !isActivatedAtHeight(int16(settings.ProvenInference), blockHeight) {
		return periodWork{}, nil
	}
	// The activation is recorded when the block at the activation height is applied. If it is not recorded yet,
	// the next block is at best the first one of the first period, so there is no work before it.
	finalityHeight, err := activationHeight(int16(settings.DeterministicFinality))
	if err != nil {
		if isNotFoundInHistoryOrDBErr(err) {
			return periodWork{}, nil
		}
		return periodWork{}, fmt.Errorf("failed to get activation height of generation periods: %w", err)
	}
	if blockHeight < finalityHeight {
		return periodWork{}, nil
	}
	start, ok, err := previousGenerationPeriodStart(finalityHeight, blockHeight, b.settings.GenerationPeriod)
	if err != nil {
		return periodWork{}, fmt.Errorf("failed to get work period at height %d: %w", height, err)
	}
	if !ok {
		return periodWork{}, nil
	}
	total, err := getEntry.integerValue(*registry, totalWorkKey(start))
	if err != nil {
		return periodWork{}, fmt.Errorf("failed to get total work of period %d: %w", start, err)
	}
	if total <= 0 {
		return periodWork{}, nil
	}
	return periodWork{
		start:    start,
		total:    total,
		registry: *registry,
		scheme:   b.settings.AddressSchemeCharacter,
		getEntry: getEntry,
	}, nil
}

// periodWork is the work recorded by the registry for one generation period. The total is already read, the work of
// a generator is read on demand. The zero value means that there is no work, it doesn't change balances.
type periodWork struct {
	getEntry dataEntryGetter
	start    proto.Height
	total    int64
	registry proto.WavesAddress
	scheme   proto.Scheme
}

// boost returns the balance of the generator increased by its share of the work.
func (w periodWork) boost(generator proto.AddressID, balance uint64) (uint64, error) {
	if w.total <= 0 || balance == 0 {
		return balance, nil
	}
	addr, err := generator.ToWavesAddress(w.scheme)
	if err != nil {
		return 0, fmt.Errorf("failed to get address of generator: %w", err)
	}
	work, err := w.getEntry.integerValue(w.registry, workKey(w.start, addr))
	if err != nil {
		return 0, fmt.Errorf("failed to get work of generator %s in period %d: %w", addr.String(), w.start, err)
	}
	boosted, err := boostBalance(balance, work, w.total)
	if err != nil {
		return 0, fmt.Errorf("failed to boost balance of generator %s: %w", addr.String(), err)
	}
	return boosted, nil
}
