package state

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"sort"

	"github.com/ccoveille/go-safecast/v2"
	"github.com/fxamacker/cbor/v2"
	"github.com/pkg/errors"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/keyvalue"
	"github.com/wavesplatform/gowaves/pkg/logging"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/types"
	"github.com/wavesplatform/gowaves/pkg/util/common"
)

type wavesValue struct {
	profile       balanceProfile
	leaseChange   bool
	balanceChange bool
}

type balanceProfile struct {
	Balance  uint64 `cbor:"0,keyasint"`
	LeaseIn  int64  `cbor:"1,keyasint"`
	LeaseOut int64  `cbor:"2,keyasint"`
	Deposit  uint64 `cbor:"3,keyasint"`
}

// effectiveBalanceUnchecked returns effective balance without checking for account challenging.
// Effective balance is calculated as: Balance + LeaseIn - LeaseOut - Deposit.
// The function MUST be used ONLY in the context where account challenging IS CHECKED.
func (bp *balanceProfile) effectiveBalanceUnchecked() (uint64, error) {
	r0, err := common.AddInt(bp.BalanceAsInt64(), bp.LeaseIn) // Balance + LeaseIn.
	if err != nil {
		return 0, err
	}
	r1, err := common.SubInt(r0, bp.LeaseOut) // (Balance + LeaseIn) - LeaseOut.
	if err != nil {
		return 0, err
	}
	r2, err := common.SubInt(r1, bp.DepositAsInt64()) // ((Balance + LeaseIn) - LeaseOut) - Deposit.
	if err != nil {
		return 0, err
	}
	r, err := safecast.Convert[uint64](r2)
	if err != nil {
		return 0, fmt.Errorf("invalid effective balance value: %w", err)
	}
	return r, nil
}

type challengedChecker func(proto.AddressID, proto.Height) (bool, error)

func (bp *balanceProfile) effectiveBalance(
	challengedCheck challengedChecker, // Function to check if the account is challenged.
	addrID proto.AddressID, // Address ID of the current balanceProfile.
	currentHeight proto.Height, // Current height.
) (uint64, error) {
	challenged, err := challengedCheck(addrID, currentHeight)
	if err != nil {
		return 0, err
	}
	if challenged {
		return 0, nil // Challenged account has 0 effective balance.
	}
	return bp.effectiveBalanceUnchecked()
}

func (bp *balanceProfile) spendableBalance() uint64 {
	r0, err := common.SubInt(bp.BalanceAsInt64(), bp.LeaseOut)
	if err != nil {
		panic(fmt.Errorf("spendable balance calculation failed: %w", err))
	}
	r1, err := common.SubInt(r0, bp.DepositAsInt64())
	if err != nil {
		panic(fmt.Errorf("spendable balance calculation failed: %w", err))
	}
	return safecast.MustConvert[uint64](r1)
}

func (bp *balanceProfile) LeaseInAsUint64() uint64 {
	return safecast.MustConvert[uint64](bp.LeaseIn)
}

func (bp *balanceProfile) LeaseOutAsUint64() uint64 {
	return safecast.MustConvert[uint64](bp.LeaseOut)
}

func (bp *balanceProfile) BalanceAsInt64() int64 {
	return safecast.MustConvert[int64](bp.Balance)
}

func (bp *balanceProfile) DepositAsInt64() int64 {
	return safecast.MustConvert[int64](bp.Deposit)
}

type wavesBalanceRecord struct {
	balanceProfile
}

func (r *wavesBalanceRecord) marshalBinary() ([]byte, error) {
	return cbor.Marshal(r)
}

func (r *wavesBalanceRecord) unmarshalBinary(data []byte) error {
	return cbor.Unmarshal(data, r)
}

type assetBalanceRecord struct {
	Balance uint64 `cbor:"0,keyasint"`
}

func (r *assetBalanceRecord) marshalBinary() ([]byte, error) {
	return cbor.Marshal(r)
}

func (r *assetBalanceRecord) unmarshalBinary(data []byte) error {
	return cbor.Unmarshal(data, r)
}

type heights []proto.Height

func (h heights) Len() int { return len(h) }

func (h heights) Less(i, j int) bool { return h[i] < h[j] }

func (h heights) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h heights) Last() proto.Height {
	if len(h) == 0 {
		return 0
	}
	return h[len(h)-1]
}

type challengedAddressRecord struct {
	Heights heights `cbor:"0,keyasint"`
}

func (c *challengedAddressRecord) marshalBinary() ([]byte, error) { return cbor.Marshal(c) }

func (c *challengedAddressRecord) unmarshalBinary(data []byte) error { return cbor.Unmarshal(data, c) }

func (c *challengedAddressRecord) appendHeight(height proto.Height) {
	prevLast := c.Heights.Last()
	c.Heights = append(c.Heights, height)
	if prevLast > height { // Heights are not sorted in ascending order.
		sort.Sort(c.Heights)
	}
}

type leaseBalanceRecordForHashes struct {
	addr     *proto.WavesAddress
	leaseIn  int64
	leaseOut int64
}

func (lc *leaseBalanceRecordForHashes) less(other stateComponent) bool {
	lc2 := other.(*leaseBalanceRecordForHashes)
	return bytes.Compare(lc.addr[:], lc2.addr[:]) == -1
}

func (lc *leaseBalanceRecordForHashes) writeTo(w io.Writer) error {
	if _, err := w.Write(lc.addr[:]); err != nil {
		return err
	}
	leaseInBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(leaseInBytes, uint64(lc.leaseIn))
	if _, err := w.Write(leaseInBytes); err != nil {
		return err
	}
	leaseOutBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(leaseOutBytes, uint64(lc.leaseOut))
	if _, err := w.Write(leaseOutBytes); err != nil {
		return err
	}
	return nil
}

type wavesRecordForHashes struct {
	addr    *proto.WavesAddress
	balance uint64
}

func (wc *wavesRecordForHashes) less(other stateComponent) bool {
	wc2 := other.(*wavesRecordForHashes)
	return bytes.Compare(wc.addr[:], wc2.addr[:]) == -1
}

func (wc *wavesRecordForHashes) writeTo(w io.Writer) error {
	if _, err := w.Write(wc.addr[:]); err != nil {
		return err
	}
	balanceBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(balanceBytes, wc.balance)
	if _, err := w.Write(balanceBytes); err != nil {
		return err
	}
	return nil
}

type assetRecordForHashes struct {
	addr    *proto.WavesAddress
	asset   crypto.Digest
	balance uint64
}

func (ac *assetRecordForHashes) less(other stateComponent) bool {
	ac2 := other.(*assetRecordForHashes)
	val := bytes.Compare(ac.addr[:], ac2.addr[:])
	if val > 0 {
		return false
	} else if val == 0 {
		return bytes.Compare(ac.asset[:], ac2.asset[:]) == -1
	}
	return true
}

func (ac *assetRecordForHashes) writeTo(w io.Writer) error {
	if _, err := w.Write(ac.addr[:]); err != nil {
		return err
	}
	if _, err := w.Write(ac.asset[:]); err != nil {
		return err
	}
	balanceBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(balanceBytes, ac.balance)
	if _, err := w.Write(balanceBytes); err != nil {
		return err
	}
	return nil
}

type assetInfoGetter interface {
	assetInfo(assetID proto.AssetID) (*assetInfo, error)
	newestConstInfo(assetID proto.AssetID) (*assetConstInfo, error)
}

type balances struct {
	db keyvalue.IterableKeyVal
	hs *historyStorage

	assets assetInfoGetter

	emptyHash         crypto.Digest
	wavesHashesState  map[proto.BlockID]*stateForHashes
	wavesHashes       map[proto.BlockID]crypto.Digest
	assetsHashesState map[proto.BlockID]*stateForHashes
	assetsHashes      map[proto.BlockID]crypto.Digest
	leaseHashesState  map[proto.BlockID]*stateForHashes
	leaseHashes       map[proto.BlockID]crypto.Digest

	calculateHashes bool
	sets            *settings.BlockchainSettings

	workBoost *workBoost // Boosts generating balances by the recorded work.
}

func newBalances(
	db keyvalue.IterableKeyVal,
	hs *historyStorage,
	assets assetInfoGetter,
	boost *workBoost,
	sets *settings.BlockchainSettings,
	calcHashes bool,
) (*balances, error) {
	emptyHash, err := crypto.FastHash(nil)
	if err != nil {
		return nil, err
	}
	return &balances{
		db:                db,
		hs:                hs,
		assets:            assets,
		calculateHashes:   calcHashes,
		sets:              sets,
		workBoost:         boost,
		emptyHash:         emptyHash,
		wavesHashesState:  make(map[proto.BlockID]*stateForHashes),
		wavesHashes:       make(map[proto.BlockID]crypto.Digest),
		assetsHashesState: make(map[proto.BlockID]*stateForHashes),
		assetsHashes:      make(map[proto.BlockID]crypto.Digest),
		leaseHashesState:  make(map[proto.BlockID]*stateForHashes),
		leaseHashes:       make(map[proto.BlockID]crypto.Digest),
	}, nil
}

func (s *balances) wavesHashAt(blockID proto.BlockID) crypto.Digest {
	hash, ok := s.wavesHashes[blockID]
	if !ok {
		return s.emptyHash
	}
	return hash
}

func (s *balances) assetsHashAt(blockID proto.BlockID) crypto.Digest {
	hash, ok := s.assetsHashes[blockID]
	if !ok {
		return s.emptyHash
	}
	return hash
}

func (s *balances) leaseHashAt(blockID proto.BlockID) crypto.Digest {
	hash, ok := s.leaseHashes[blockID]
	if !ok {
		return s.emptyHash
	}
	return hash
}

func (s *balances) generateZeroLeaseBalanceSnapshotsForAllLeases() ([]proto.LeaseBalanceSnapshot, error) {
	iter, err := s.hs.newNewestTopEntryIterator(wavesBalance)
	if err != nil {
		return nil, err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	var zeroLeaseBalanceSnapshots []proto.LeaseBalanceSnapshot
	for iter.Next() {
		key := keyvalue.SafeKey(iter)
		recordBytes := keyvalue.SafeValue(iter)
		var r wavesBalanceRecord
		if umErr := r.unmarshalBinary(recordBytes); umErr != nil {
			return nil, umErr
		}
		if r.LeaseIn == 0 && r.LeaseOut == 0 {
			// Empty lease balance, no need to reset.
			continue
		}
		var k wavesBalanceKey
		if umErr := k.unmarshal(key); umErr != nil {
			return nil, umErr
		}
		addr, waErr := k.address.ToWavesAddress(s.sets.AddressSchemeCharacter)
		if waErr != nil {
			return nil, waErr
		}
		slog.Info("Resetting lease balance", "address", addr.String())
		zeroLeaseBalanceSnapshots = append(zeroLeaseBalanceSnapshots, proto.LeaseBalanceSnapshot{
			Address:  addr,
			LeaseIn:  0,
			LeaseOut: 0,
		})
	}
	return zeroLeaseBalanceSnapshots, nil
}

func (s *balances) generateLeaseBalanceSnapshotsForLeaseOverflows() (
	[]proto.LeaseBalanceSnapshot, map[proto.WavesAddress]struct{}, error,
) {
	iter, err := s.hs.newNewestTopEntryIterator(wavesBalance)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	var leaseBalanceSnapshots []proto.LeaseBalanceSnapshot
	overflowedAddresses := make(map[proto.WavesAddress]struct{})
	for iter.Next() {
		key := keyvalue.SafeKey(iter)
		recordBytes := keyvalue.SafeValue(iter)
		var r wavesBalanceRecord
		if umErr := r.unmarshalBinary(recordBytes); umErr != nil {
			return nil, nil, umErr
		}
		if r.BalanceAsInt64() < r.LeaseOut {
			var k wavesBalanceKey
			if umErr := k.unmarshal(key); umErr != nil {
				return nil, nil, umErr
			}
			wavesAddr, waErr := k.address.ToWavesAddress(s.sets.AddressSchemeCharacter)
			if waErr != nil {
				return nil, nil, waErr
			}
			slog.Info("Resolving lease overflow", "address", wavesAddr.String(), "old", r.LeaseOut, "new", 0)
			overflowedAddresses[wavesAddr] = struct{}{}
			leaseBalanceSnapshots = append(leaseBalanceSnapshots, proto.LeaseBalanceSnapshot{
				Address:  wavesAddr,
				LeaseIn:  r.LeaseInAsUint64(),
				LeaseOut: 0,
			})
		}
	}
	return leaseBalanceSnapshots, overflowedAddresses, err
}

func (s *balances) generateCorrectingLeaseBalanceSnapshotsForInvalidLeaseIns(
	correctLeaseIns map[proto.WavesAddress]int64,
) ([]proto.LeaseBalanceSnapshot, error) {
	iter, err := s.hs.newNewestTopEntryIterator(wavesBalance)
	if err != nil {
		return nil, err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	var correctLeaseBalanceSnapshots []proto.LeaseBalanceSnapshot
	slog.Info("Started to cancel invalid leaseIns")
	for iter.Next() {
		key := keyvalue.SafeKey(iter)
		recordBytes := keyvalue.SafeValue(iter)
		var r wavesBalanceRecord
		if umErr := r.unmarshalBinary(recordBytes); umErr != nil {
			return nil, umErr
		}
		var k wavesBalanceKey
		if umErr := k.unmarshal(key); umErr != nil {
			return nil, umErr
		}
		correctLeaseIn := int64(0)
		wavesAddress, waErr := k.address.ToWavesAddress(s.sets.AddressSchemeCharacter)
		if waErr != nil {
			return nil, waErr
		}
		if leaseIn, ok := correctLeaseIns[wavesAddress]; ok {
			correctLeaseIn = leaseIn
		}
		if r.LeaseIn != correctLeaseIn {
			slog.Info("Invalid leaseIn detected; fixing it", "address", wavesAddress.String(),
				"invalid", r.LeaseIn, "correct", correctLeaseIn)
			cli, cErr := safecast.Convert[uint64](correctLeaseIn)
			if cErr != nil {
				return nil, fmt.Errorf("failed to convert leaseIn to uint64: %w", cErr)
			}
			correctLeaseBalanceSnapshots = append(correctLeaseBalanceSnapshots, proto.LeaseBalanceSnapshot{
				Address:  wavesAddress,
				LeaseIn:  cli,
				LeaseOut: r.LeaseOutAsUint64(),
			})
		}
	}
	slog.Info("Finished to cancel invalid leaseIns")
	return correctLeaseBalanceSnapshots, nil
}

func (s *balances) generateLeaseBalanceSnapshotsWithProvidedChanges(
	changes map[proto.WavesAddress]balanceDiff,
) ([]proto.LeaseBalanceSnapshot, error) {
	slog.Info("Updating balances for cancelled leases")
	leaseBalanceSnapshots := make([]proto.LeaseBalanceSnapshot, 0, len(changes))
	for a, bd := range changes {
		k := wavesBalanceKey{address: a.ID()}
		r, err := s.newestWavesRecord(k.bytes())
		if err != nil {
			return nil, err
		}
		profile := r.balanceProfile
		newProfile, err := bd.applyTo(profile)
		if err != nil {
			return nil, err
		}

		leaseBalanceSnapshots = append(leaseBalanceSnapshots, proto.LeaseBalanceSnapshot{
			Address:  a,
			LeaseIn:  newProfile.LeaseInAsUint64(),
			LeaseOut: newProfile.LeaseOutAsUint64(),
		})
		slog.Info("Balance of address changed", "address", a.String(),
			"oldBalance", profile.Balance, "oldLIn", profile.LeaseIn, "oldLOut", profile.LeaseOut,
			"newBalance", newProfile.Balance, "newLIn", newProfile.LeaseIn, "newLOut", newProfile.LeaseOut)
	}
	slog.Info("Finished to update balances")
	return leaseBalanceSnapshots, nil
}

type reducedFeaturesState interface {
	isActivatedAtHeight(featureID int16, height uint64) bool
	activationHeight(featureID int16) (uint64, error)
}

// nftList returns list of NFTs for the given address.
// Since activation of feature #15 this method returns only tokens that are issued
// as NFT (amount: 1, decimal places: 0, reissuable: false) after activation of feature #13.
// Before activation of feature #15 the method returned all the assets that are issued as NFT.
func (s *balances) nftList(
	addr proto.AddressID,
	limit uint64,
	afterAssetID *proto.AssetID, // optional parameter
	height proto.Height,
	feats reducedFeaturesState,
) ([]crypto.Digest, error) {
	blockV5Activated := feats.isActivatedAtHeight(int16(settings.BlockV5), height)
	reducedNFTFeeActivationHeight := uint64(math.MaxUint64) // init with max value if feature is not activated
	if feats.isActivatedAtHeight(int16(settings.ReducedNFTFee), height) {
		var err error
		reducedNFTFeeActivationHeight, err = feats.activationHeight(int16(settings.ReducedNFTFee))
		if err != nil {
			return nil, errors.Wrap(err, "failed to get activation height for ReducedNFTFee feature")
		}
	}

	key := assetBalanceKey{address: addr}
	iter, err := s.hs.newTopEntryIteratorByPrefix(key.addressPrefix())
	if err != nil {
		return nil, err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	var k assetBalanceKey
	if afterAssetID != nil {
		// Iterate until `afterAssetID` asset is found.
		target := *afterAssetID
		for iter.Next() {
			keyBytes := keyvalue.SafeKey(iter)
			if err := k.unmarshal(keyBytes); err != nil {
				return nil, err
			}
			if k.asset == target {
				break
			}
		}
	}
	return collectNFTs(iter, s.assets, k, limit, blockV5Activated, reducedNFTFeeActivationHeight)
}

func collectNFTs(
	iter *topEntryIterator,
	assets assetInfoGetter,
	k assetBalanceKey,
	limit uint64,
	blockV5Activated bool,
	reducedNFTFeeActivationHeight uint64,
) ([]crypto.Digest, error) {
	var r assetBalanceRecord
	var res []crypto.Digest
	for iter.Next() {
		if uint64(len(res)) >= limit {
			break
		}
		recordBytes := keyvalue.SafeValue(iter)
		if err := r.unmarshalBinary(recordBytes); err != nil {
			return nil, err
		}
		if r.Balance == 0 {
			continue
		}
		keyBytes := keyvalue.SafeKey(iter)
		if err := k.unmarshal(keyBytes); err != nil {
			return nil, err
		}
		ai, aiErr := assets.assetInfo(k.asset)
		if aiErr != nil {
			return nil, aiErr
		}
		if blockV5Activated && ai.IssueHeight < reducedNFTFeeActivationHeight {
			continue // after feature 15 activation we return only NFTs which are issued after feature 13 activation
		}
		nft := ai.IsNFT
		if nft {
			res = append(res, proto.ReconstructDigest(k.asset, ai.Tail))
		}
	}
	return res, nil
}

func (s *balances) wavesAddressesNumber() (uint64, error) {
	iter, err := s.hs.newTopEntryIterator(wavesBalance)
	if err != nil {
		return 0, err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	addressesNumber := uint64(0)
	for iter.Next() {
		recordBytes := keyvalue.SafeValue(iter)
		var r wavesBalanceRecord
		if umErr := r.unmarshalBinary(recordBytes); umErr != nil {
			return 0, umErr
		}
		if r.Balance > 0 {
			addressesNumber++
		}
	}
	return addressesNumber, nil
}

func minEffectiveBalanceInRangeCommon(records [][]byte) (uint64, error) {
	minBalance := uint64(math.MaxUint64)
	for _, recordBytes := range records {
		var rec wavesBalanceRecord
		if err := rec.unmarshalBinary(recordBytes); err != nil {
			return 0, err
		}
		effectiveBal, err := rec.effectiveBalanceUnchecked()
		if err != nil {
			return 0, err
		}
		if effectiveBal < minBalance {
			minBalance = effectiveBal
		}
	}
	if minBalance == math.MaxUint64 {
		// This is the case when records is empty.
		// This actually means that address has no balance records, i.e., it has 0 balance.
		minBalance = 0
	}
	return minBalance, nil
}

// generatingBalance returns the generating balance at the given height according to the flushed state, including
// the boost by the work recorded in the registry (feature ProvenInference).
func (s *balances) generatingBalance(addr proto.AddressID, height proto.Height) (uint64, error) {
	startHeight, endHeight := s.sets.RangeForGeneratingBalanceByHeight(height)
	gb, err := s.minEffectiveBalanceInRange(addr, startHeight, endHeight)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to get min effective balance with startHeight %d and endHeight %d",
			startHeight, endHeight)
	}
	work, err := s.workBoost.workAt(height)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to get work at height %d", height)
	}
	return work.boost(addr, gb)
}

// newestGeneratingBalance does the same as generatingBalance, but takes into account the not yet flushed changes.
// To get balances of many accounts at the same height use newestGeneratingBalancesAt.
func (s *balances) newestGeneratingBalance(addr proto.AddressID, height proto.Height) (uint64, error) {
	generatingBalanceOf, err := s.newestGeneratingBalancesAt(height)
	if err != nil {
		return 0, err
	}
	return generatingBalanceOf(addr)
}

// generatingBalanceGetter returns the generating balance of the account at a fixed height.
type generatingBalanceGetter func(addr proto.AddressID) (uint64, error)

// newestGeneratingBalancesAt returns the function that gives the newest generating balances of accounts at the given
// height. The total work is read only once, when this method is called, so the function must not be kept after the
// state is changed.
func (s *balances) newestGeneratingBalancesAt(height proto.Height) (generatingBalanceGetter, error) {
	work, err := s.workBoost.newestWorkAt(height, nil)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get newest work at height %d", height)
	}
	return func(addr proto.AddressID) (uint64, error) {
		gb, gbErr := s.newestGeneratingBalanceWithoutBoost(addr, height)
		if gbErr != nil {
			return 0, gbErr
		}
		return work.boost(addr, gb)
	}, nil
}

// newestGeneratingBalanceWithoutBoost returns the newest generating balance before the boost by the recorded work.
// It is only for the callers that change the balance first: the commitment check and Ride. They have to pass
// the result to boostNewestGeneratingBalance. All others must use newestGeneratingBalance.
func (s *balances) newestGeneratingBalanceWithoutBoost(addr proto.AddressID, height proto.Height) (uint64, error) {
	startHeight, endHeight := s.sets.RangeForGeneratingBalanceByHeight(height)
	gb, err := s.newestMinEffectiveBalanceInRange(addr, startHeight, endHeight)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to get newest min effective balance with startHeight %d and endHeight %d",
			startHeight, endHeight)
	}
	return gb, nil
}

// boostNewestGeneratingBalance boosts the balance, which the caller made from the result of
// newestGeneratingBalanceWithoutBoost for the same address and height, by the newest recorded work.
// The entries changed by the running script replace the entries of the state, changed is nil if there is no script.
func (s *balances) boostNewestGeneratingBalance(
	addr proto.AddressID, height proto.Height, balance uint64, changed types.ChangedDataEntryGetter,
) (uint64, error) {
	work, err := s.workBoost.newestWorkAt(height, changed)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to get newest work at height %d", height)
	}
	return work.boost(addr, balance)
}

func (s *balances) storeChallenge(
	challenger, challenged proto.AddressID,
	challengedBlockHeight proto.Height, // Height of the block with the challenged header.
	blockID proto.BlockID,
) error {
	// Check if challenger and challenged addresses are the same. Self-challenge is not allowed.
	if challenger.Equal(challenged) {
		return errors.New("challenger and challenged addresses are the same")
	}
	if err := s.storeChallengeHeightForAddr(challenged, challengedBlockHeight, blockID); err != nil {
		return errors.Wrapf(err, "failed to store challenge height for challenged at height %d",
			challengedBlockHeight,
		)
	}
	return nil
}

// storeChallengeHeightForAddr stores the height of the block at which the address was challenged.
func (s *balances) storeChallengeHeightForAddr(
	challenged proto.AddressID,
	challengedBlockHeight proto.Height,
	blockID proto.BlockID,
) error {
	key := challengedAddressKey{address: challenged}
	keyBytes := key.bytes()
	recordBytes, err := s.hs.newestTopEntryData(keyBytes)
	if err != nil {
		if isNotFoundInHistoryOrDBErr(err) { // No record found, create new one.
			r := challengedAddressRecord{Heights: []proto.Height{challengedBlockHeight}}
			data, mErr := r.marshalBinary()
			if mErr != nil {
				return errors.Wrap(mErr, "failed to marshal record to binary data")
			}
			return s.hs.addNewEntry(challengedAddress, keyBytes, data, blockID)
		}
		return err
	}
	var r challengedAddressRecord
	if uErr := r.unmarshalBinary(recordBytes); uErr != nil {
		return errors.Wrap(uErr, "failed to unmarshal record from binary data")
	}
	r.appendHeight(challengedBlockHeight) // Append new height to the list.
	recordBytes, err = r.marshalBinary()
	if err != nil {
		return errors.Wrap(err, "failed to marshal record to binary data")
	}
	return s.hs.addNewEntry(challengedAddress, keyBytes, recordBytes, blockID)
}

type entryDataGetter func(key []byte) ([]byte, error)

// isChallengedAddressInRangeCommon checks if the address was challenged in the given range of heights.
// startHeight and endHeight are inclusive.
func isChallengedAddressInRangeCommon(
	getEntryData entryDataGetter,
	addr proto.AddressID,
	startHeight, endHeight proto.Height,
) (bool, error) {
	key := challengedAddressKey{address: addr}
	recordBytes, err := getEntryData(key.bytes())
	if err != nil {
		if isNotFoundInHistoryOrDBErr(err) {
			return false, nil
		}
		return false, err
	}
	var r challengedAddressRecord
	if ubErr := r.unmarshalBinary(recordBytes); ubErr != nil {
		return false, errors.Wrapf(ubErr, "failed to unmarshal entry data to %T", r)
	}
	// assume that heights are sorted in ascending order
	for _, h := range slices.Backward(r.Heights) { // iterate in reverse order
		if h < startHeight { // fast path: if h < startHeight, then all other heights are also less than startHeight
			return false, nil
		}
		if startHeight <= h && h <= endHeight {
			return true, nil
		}
	}
	return false, nil
}

func (s *balances) isChallengedAddressInRange(addr proto.AddressID, startHeight, endHeight proto.Height) (bool, error) {
	return isChallengedAddressInRangeCommon(s.hs.topEntryData, addr, startHeight, endHeight)
}

func (s *balances) isChallengedAddress(addr proto.AddressID, height proto.Height) (bool, error) {
	startHeight, endHeight := height, height // we're checking only one height, so the heights are the same
	return s.isChallengedAddressInRange(addr, startHeight, endHeight)
}

func (s *balances) newestIsChallengedAddressInRange(
	addr proto.AddressID,
	startHeight, endHeight proto.Height,
) (bool, error) {
	return isChallengedAddressInRangeCommon(s.hs.newestTopEntryData, addr, startHeight, endHeight)
}

func (s *balances) newestIsChallengedAddress(addr proto.AddressID, height proto.Height) (bool, error) {
	startHeight, endHeight := height, height // we're checking only one height, so the heights are the same
	return s.newestIsChallengedAddressInRange(addr, startHeight, endHeight)
}

// minEffectiveBalanceInRange returns minimal effective balance in range [startHeight, endHeight].
//
// IMPORTANT NOTE: this method returns saved on disk data, for the newest data use newestMinEffectiveBalanceInRange.
//
// For getting the generating balance, use generatingBalance.
//
// If address is not challenged, then we can get the minimal effective balance.
// Though if startHeight == endHeight and addr was a challenger at this height, then we still should return
// its effective balance without a challenger bonus.
// This is because the bonus is applied only to the generating balance at the given height.
func (s *balances) minEffectiveBalanceInRange(addr proto.AddressID, startHeight, endHeight uint64) (uint64, error) {
	isChallengedAddr, err := s.isChallengedAddressInRange(addr, startHeight, endHeight)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to check if address is challenged")
	}
	if isChallengedAddr { // Address is challenged, return 0 intentionally.
		return 0, nil
	}
	key := wavesBalanceKey{address: addr}
	records, err := s.hs.entriesDataInHeightRange(key.bytes(), startHeight, endHeight)
	if err != nil {
		return 0, err
	}
	return minEffectiveBalanceInRangeCommon(records)
}

// newestMinEffectiveBalanceInRange returns minimal effective balance in range [startHeight, endHeight].
//
// For getting the newest generating balance, use newestGeneratingBalance.
//
// If address is not challenged, then we can get the minimal effective balance.
// Though if startHeight == endHeight and addr was a challenger at this height, then we still should return
// its effective balance without a challenger bonus.
// This is because the bonus is applied only to the generating balance at the given height.
func (s *balances) newestMinEffectiveBalanceInRange(addr proto.AddressID, startHeight, endHeight uint64) (uint64, error) {
	isChallengedAddr, err := s.newestIsChallengedAddressInRange(addr, startHeight, endHeight)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to check if address is challenged")
	}
	if isChallengedAddr { // Address is challenged, return 0 intentionally.
		return 0, nil
	}
	key := wavesBalanceKey{address: addr}
	records, err := s.hs.newestEntriesDataInHeightRange(key.bytes(), startHeight, endHeight)
	if err != nil {
		return 0, err
	}
	return minEffectiveBalanceInRangeCommon(records)
}

func (s *balances) assetBalanceFromRecordBytes(recordBytes []byte) (uint64, error) {
	var record assetBalanceRecord
	if err := record.unmarshalBinary(recordBytes); err != nil {
		return 0, err
	}
	return record.Balance, nil
}

func (s *balances) assetBalance(addr proto.AddressID, assetID proto.AssetID) (uint64, error) {
	key := assetBalanceKey{address: addr, asset: assetID}
	recordBytes, err := s.hs.topEntryData(key.bytes())
	if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
		// Unknown address, expected behavior is to return 0 and no errors in this case.
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	return s.assetBalanceFromRecordBytes(recordBytes)
}

func (s *balances) newestAssetBalance(addr proto.AddressID, asset proto.AssetID) (uint64, error) {
	key := assetBalanceKey{address: addr, asset: asset}
	recordBytes, err := s.hs.newestTopEntryData(key.bytes())
	if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
		// Unknown address, expected behavior is to return 0 and no errors in this case.
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	return s.assetBalanceFromRecordBytes(recordBytes)
}

func (s *balances) newestWavesRecord(key []byte) (wavesBalanceRecord, error) {
	recordBytes, err := s.hs.newestTopEntryData(key)
	if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
		// Unknown address, expected behavior is to return empty profile and no errors in this case.
		return wavesBalanceRecord{}, nil
	} else if err != nil {
		return wavesBalanceRecord{}, err
	}
	var rec wavesBalanceRecord
	if umErr := rec.unmarshalBinary(recordBytes); umErr != nil {
		return wavesBalanceRecord{}, umErr
	}
	return rec, nil
}

// newestWavesBalance returns newest waves balanceProfile.
func (s *balances) newestWavesBalance(addr proto.AddressID) (balanceProfile, error) {
	key := wavesBalanceKey{address: addr}
	r, err := s.newestWavesRecord(key.bytes())
	if err != nil {
		return balanceProfile{}, err
	}
	return r.balanceProfile, nil
}

func (s *balances) wavesRecord(key []byte) (wavesBalanceRecord, error) {
	recordBytes, err := s.hs.topEntryData(key)
	if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
		// Unknown address, expected behavior is to return empty profile and no errors in this case.
		return wavesBalanceRecord{}, nil
	} else if err != nil {
		return wavesBalanceRecord{}, err
	}
	var rec wavesBalanceRecord
	if umErr := rec.unmarshalBinary(recordBytes); umErr != nil {
		return wavesBalanceRecord{}, errors.Wrapf(umErr, "failed to unmarshal data to %T", rec)
	}
	return rec, nil
}

// wavesBalance returns stored waves balanceProfile.
// IMPORTANT NOTE: this method returns saved on disk data, for the newest data use newestWavesBalance.
func (s *balances) wavesBalance(addr proto.AddressID) (balanceProfile, error) {
	key := wavesBalanceKey{address: addr}
	r, err := s.wavesRecord(key.bytes())
	if err != nil {
		return balanceProfile{}, err
	}
	return r.balanceProfile, nil
}

func (s *balances) calculateStateHashesAssetBalance(addr proto.AddressID, assetID proto.AssetID,
	balance uint64, blockID proto.BlockID, keyStr string) error {
	info, err := s.assets.newestConstInfo(assetID)
	if err != nil {
		return err
	}
	wavesAddress, err := addr.ToWavesAddress(s.sets.AddressSchemeCharacter)
	if err != nil {
		return err
	}
	fullAssetID := proto.ReconstructDigest(assetID, info.Tail)
	ac := &assetRecordForHashes{
		addr:    &wavesAddress,
		asset:   fullAssetID,
		balance: balance,
	}
	if _, ok := s.assetsHashesState[blockID]; !ok {
		s.assetsHashesState[blockID] = newStateForHashes()
	}
	s.assetsHashesState[blockID].set(keyStr, ac)
	return nil
}

func (s *balances) setAssetBalance(addr proto.AddressID, assetID proto.AssetID, balance uint64, blockID proto.BlockID) error {
	key := assetBalanceKey{address: addr, asset: assetID}
	keyBytes := key.bytes()
	keyStr := string(keyBytes)
	record := assetBalanceRecord{balance}
	recordBytes, err := record.marshalBinary()
	if err != nil {
		return err
	}
	if s.calculateHashes {
		shErr := s.calculateStateHashesAssetBalance(addr, assetID, balance, blockID, keyStr)
		if shErr != nil {
			return shErr
		}
	}
	return s.hs.addNewEntry(assetBalance, keyBytes, recordBytes, blockID)
}

func (s *balances) calculateStateHashesWavesBalance(addr proto.AddressID, balance wavesValue,
	blockID proto.BlockID, keyStr string, record wavesBalanceRecord) error {
	wavesAddress, err := addr.ToWavesAddress(s.sets.AddressSchemeCharacter)
	if err != nil {
		return err
	}
	if balance.balanceChange {
		wc := &wavesRecordForHashes{
			addr:    &wavesAddress,
			balance: record.Balance,
		}
		if _, ok := s.wavesHashesState[blockID]; !ok {
			s.wavesHashesState[blockID] = newStateForHashes()
		}
		s.wavesHashesState[blockID].set(keyStr, wc)
	}
	if balance.leaseChange {
		lc := &leaseBalanceRecordForHashes{
			addr:     &wavesAddress,
			leaseIn:  record.LeaseIn,
			leaseOut: record.LeaseOut,
		}
		if _, ok := s.leaseHashesState[blockID]; !ok {
			s.leaseHashesState[blockID] = newStateForHashes()
		}
		s.leaseHashesState[blockID].set(keyStr, lc)
	}
	return nil
}

func (s *balances) setWavesBalance(addr proto.AddressID, balance wavesValue, blockID proto.BlockID) error {
	key := wavesBalanceKey{address: addr}
	keyBytes := key.bytes()
	keyStr := string(keyBytes)
	rec := wavesBalanceRecord{balance.profile}
	recordBytes, err := rec.marshalBinary()
	if err != nil {
		return err
	}
	if s.calculateHashes {
		shErr := s.calculateStateHashesWavesBalance(addr, balance, blockID, keyStr, rec)
		if shErr != nil {
			return shErr
		}
	}
	return s.hs.addNewEntry(wavesBalance, keyBytes, recordBytes, blockID)
}

func (s *balances) prepareHashes() error {
	for blockID, st := range s.wavesHashesState {
		res, err := st.hash()
		if err != nil {
			return err
		}
		s.wavesHashes[blockID] = res
	}
	for blockID, st := range s.assetsHashesState {
		res, err := st.hash()
		if err != nil {
			return err
		}
		s.assetsHashes[blockID] = res
	}
	for blockID, st := range s.leaseHashesState {
		res, err := st.hash()
		if err != nil {
			return err
		}
		s.leaseHashes[blockID] = res
	}
	return nil
}

func (s *balances) reset() {
	if !s.calculateHashes {
		return
	}
	s.wavesHashesState = make(map[proto.BlockID]*stateForHashes)
	s.wavesHashes = make(map[proto.BlockID]crypto.Digest)
	s.assetsHashesState = make(map[proto.BlockID]*stateForHashes)
	s.assetsHashes = make(map[proto.BlockID]crypto.Digest)
	s.leaseHashesState = make(map[proto.BlockID]*stateForHashes)
	s.leaseHashes = make(map[proto.BlockID]crypto.Digest)
}

func (s *balances) resetDeposit(addr proto.AddressID, blockID proto.BlockID) (uint64, uint64, error) {
	balance, err := s.newestWavesBalance(addr)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to reset deposit: %w", err)
	}
	before := balance.Deposit
	after, err := common.SubInt(before, Deposit)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to reset deposit: %w", err)
	}
	balance.Deposit = after
	v := wavesValue{
		profile:       balance,
		leaseChange:   false,
		balanceChange: false,
	}
	if sbErr := s.setWavesBalance(addr, v, blockID); sbErr != nil {
		return 0, 0, fmt.Errorf("failed to reset deposit: %w", sbErr)
	}
	return before, after, nil
}
