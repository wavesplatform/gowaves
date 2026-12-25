package state

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/wavesplatform/gowaves/pkg/keyvalue"
	"github.com/wavesplatform/gowaves/pkg/logging"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
)

const (
	activatedFeaturesRecordSize = 8
	approvedFeaturesRecordSize  = 8
	votesFeaturesRecordSize     = 8
)

type activatedFeaturesRecord struct {
	activationHeight uint64
}

func (r *activatedFeaturesRecord) marshalBinary() ([]byte, error) {
	res := make([]byte, activatedFeaturesRecordSize)
	binary.BigEndian.PutUint64(res[:8], r.activationHeight)
	return res, nil
}

func (r *activatedFeaturesRecord) unmarshalBinary(data []byte) error {
	if len(data) != activatedFeaturesRecordSize {
		return errInvalidDataSize
	}
	r.activationHeight = binary.BigEndian.Uint64(data[:8])
	return nil
}

type approvedFeaturesRecord struct {
	approvalHeight uint64
}

func (r *approvedFeaturesRecord) marshalBinary() ([]byte, error) {
	res := make([]byte, approvedFeaturesRecordSize)
	binary.BigEndian.PutUint64(res[:8], r.approvalHeight)
	return res, nil
}

func (r *approvedFeaturesRecord) unmarshalBinary(data []byte) error {
	if len(data) != approvedFeaturesRecordSize {
		return errInvalidDataSize
	}
	r.approvalHeight = binary.BigEndian.Uint64(data[:8])
	return nil
}

type votesFeaturesRecord struct {
	votesNum uint64
}

func (r *votesFeaturesRecord) marshalBinary() ([]byte, error) {
	res := make([]byte, votesFeaturesRecordSize)
	binary.BigEndian.PutUint64(res[:8], r.votesNum)
	return res, nil
}

func (r *votesFeaturesRecord) unmarshalBinary(data []byte) error {
	if len(data) != votesFeaturesRecordSize {
		return errInvalidDataSize
	}
	r.votesNum = binary.BigEndian.Uint64(data[:8])
	return nil
}

type featureActivationState struct {
	activated bool
	height    uint64
}

type features struct {
	rw                  *blockReadWriter
	db                  keyvalue.IterableKeyVal
	hs                  *historyStorage
	settings            *settings.BlockchainSettings
	definedFeaturesInfo map[settings.Feature]settings.FeatureInfo
	activationCache     map[settings.Feature]featureActivationState
	mu                  sync.Mutex
}

func newFeatures(rw *blockReadWriter, db keyvalue.IterableKeyVal, hs *historyStorage, stg *settings.BlockchainSettings,
	definedFeaturesInfo map[settings.Feature]settings.FeatureInfo) *features {
	return &features{
		rw:                  rw,
		db:                  db,
		hs:                  hs,
		settings:            stg,
		definedFeaturesInfo: definedFeaturesInfo,
		activationCache:     make(map[settings.Feature]featureActivationState),
	}
}

// addVote adds vote for feature by its featureID at given blockID.
func (f *features) addVote(featureID int16, blockID proto.BlockID) error {
	key := votesFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return err
	}
	prevVotes, err := f.newestFeatureVotes(featureID)
	if err != nil {
		return err
	}
	record := &votesFeaturesRecord{prevVotes + 1}
	recordBytes, err := record.marshalBinary()
	if err != nil {
		return err
	}
	return f.hs.addNewEntry(featureVote, keyBytes, recordBytes, blockID)
}

func (f *features) votesFromRecord(recordBytes []byte) (uint64, error) {
	var record votesFeaturesRecord
	if err := record.unmarshalBinary(recordBytes); err != nil {
		return 0, err
	}
	return record.votesNum, nil
}

func (f *features) featureVotesAtHeight(featureID int16, height uint64) (uint64, error) {
	key := votesFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.entryDataAtHeight(keyBytes, height)
	if err == keyvalue.ErrNotFound || err == errEmptyHist || recordBytes == nil {
		// 0 votes for unknown feature.
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return f.votesFromRecord(recordBytes)
}

func (f *features) featureVotes(featureID int16) (uint64, error) {
	key := votesFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.topEntryData(keyBytes)
	if err == keyvalue.ErrNotFound || err == errEmptyHist {
		// 0 votes for unknown feature.
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return f.votesFromRecord(recordBytes)
}

func (f *features) newestFeatureVotes(featureID int16) (uint64, error) {
	key := votesFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.newestTopEntryData(keyBytes)
	if err == keyvalue.ErrNotFound || err == errEmptyHist {
		// 0 votes for unknown feature.
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return f.votesFromRecord(recordBytes)
}

func (f *features) printActivationLog(featureID int16, height uint64) {
	info, ok := f.definedFeaturesInfo[settings.Feature(featureID)]
	if ok {
		slog.Info("Activating feature", "featureID", featureID, "feature", info.Description, "height", height)
	} else {
		slog.Warn("Activating UNKNOWN feature", "featureID", featureID, "height", height)
	}
	if !ok || !info.Implemented {
		slog.Warn("FATAL: UNKNOWN/UNIMPLEMENTED feature has been activated on the blockchain!")
		slog.Warn("FOR THIS REASON THE NODE IS STOPPED AUTOMATICALLY.")
		slog.Error("PLEASE, UPDATE THE NODE IMMEDIATELY!")
		panic("FATAL: UNKNOWN/UNIMPLEMENTED feature has been activated on the blockchain!")
	}
}

func (f *features) activateFeature(featureID int16, r *activatedFeaturesRecord, blockID proto.BlockID) error {
	f.clearCache()
	key := activatedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return err
	}
	recordBytes, err := r.marshalBinary()
	if err != nil {
		return err
	}
	f.printActivationLog(featureID, r.activationHeight)
	return f.hs.addNewEntry(activatedFeature, keyBytes, recordBytes, blockID)
}

// withDerivedFinality returns the height given by the function for the feature. For feature 25 "Deterministic Finality"
// it returns the height of feature 27 "Proven Inference", if that one is lower or if feature 25 has no height, because
// feature 27 switches on feature 25 too.
// The height is derived on each read and never stored, so a rollback of feature 27 restores the own activation of
// feature 25. See Scala BlockchainFeatures.withFinality.
func withDerivedFinality(featureID int16, heightOf func(featureID int16) (uint64, error)) (uint64, error) {
	own, ownErr := heightOf(featureID)
	if settings.Feature(featureID) != settings.DeterministicFinality {
		return own, ownErr
	}
	hasOwn := ownErr == nil
	if !hasOwn && !isNotFoundInHistoryOrDBErr(ownErr) {
		return 0, ownErr
	}
	derived, err := heightOf(int16(settings.ProvenInference))
	switch {
	case err != nil && !isNotFoundInHistoryOrDBErr(err):
		return 0, err
	case err != nil:
		return own, ownErr
	case hasOwn:
		return min(own, derived), nil
	default:
		return derived, nil
	}
}

func (f *features) newestIsActivatedForNBlocks(featureID int16, n int) (bool, error) {
	activationHeight, err := f.newestActivationHeight(featureID)
	if err != nil {
		if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
			return false, nil
		}
		return false, err
	}
	curBlockHeight := f.rw.addingBlockHeight()
	if curBlockHeight < uint64(n) {
		return false, nil
	}
	return curBlockHeight-uint64(n) >= activationHeight, nil
}

func (f *features) newestIsActivated(featureID int16) (bool, error) {
	defer f.mu.Unlock()
	f.mu.Lock()
	if as, ok := f.activationCache[settings.Feature(featureID)]; ok {
		return as.activated, nil
	}
	height, err := withDerivedFinality(featureID, f.newestRecordedActivationHeight)
	if err != nil {
		if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
			f.activationCache[settings.Feature(featureID)] = featureActivationState{activated: false}
			return false, nil
		}
		return false, err
	}
	f.activationCache[settings.Feature(featureID)] = featureActivationState{activated: true, height: height}
	return true, nil
}

func (f *features) isActivated(featureID int16) (bool, error) {
	defer f.mu.Unlock()
	f.mu.Lock()
	if as, ok := f.activationCache[settings.Feature(featureID)]; ok {
		return as.activated, nil
	}
	height, err := withDerivedFinality(featureID, f.recordedActivationHeight)
	if err != nil {
		if errors.Is(err, keyvalue.ErrNotFound) || errors.Is(err, errEmptyHist) {
			f.activationCache[settings.Feature(featureID)] = featureActivationState{activated: false}
			return false, nil
		}
		return false, err
	}
	f.activationCache[settings.Feature(featureID)] = featureActivationState{activated: true, height: height}
	return true, nil
}

func (f *features) newestIsActivatedAtHeight(featureID int16, height uint64) bool {
	activationHeight, err := f.newestActivationHeight(featureID)
	if err == nil {
		return height >= activationHeight
	}
	approvalHeight, err := f.newestSchedulingApprovalHeight(featureID)
	return err == nil && height >= f.settings.FeatureActivationHeight(approvalHeight)
}

func (f *features) isActivatedAtHeight(featureID int16, height uint64) bool {
	activationHeight, err := f.activationHeight(featureID)
	if err == nil {
		return height >= activationHeight
	}
	approvalHeight, err := withDerivedFinality(featureID, f.approvalHeight)
	return err == nil && height >= f.settings.FeatureActivationHeight(approvalHeight)
}

// newestIsProvenInferenceActivatedAtHeight reports whether feature 27 "Proven Inference" is activated
// at the given height, taking into account the not yet flushed changes.
// The feature switches on Deterministic Finality with the Finality Improvements rules, Ride V10 with long proofs,
// Work Boost, and the block reward of 30 WAVES with its own distribution.
func (f *features) newestIsProvenInferenceActivatedAtHeight(height uint64) bool {
	return f.newestIsActivatedAtHeight(int16(settings.ProvenInference), height)
}

// isProvenInferenceActivatedAtHeight reports whether feature 27 "Proven Inference" is activated
// at the given height according to the flushed state.
func (f *features) isProvenInferenceActivatedAtHeight(height uint64) bool {
	return f.isActivatedAtHeight(int16(settings.ProvenInference), height)
}

// newestRecordedActivationHeight returns the activation height from the own activation record of the feature,
// taking into account the not yet flushed changes.
// It doesn't derive the activation of feature 25, see withDerivedFinality.
func (f *features) newestRecordedActivationHeight(featureID int16) (uint64, error) {
	key := activatedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.newestTopEntryData(keyBytes)
	if err != nil {
		return 0, err
	}
	var record activatedFeaturesRecord
	if err := record.unmarshalBinary(recordBytes); err != nil {
		return 0, err
	}
	return record.activationHeight, nil
}

// recordedActivationHeight does the same as newestRecordedActivationHeight, but according to the flushed state.
func (f *features) recordedActivationHeight(featureID int16) (uint64, error) {
	key := activatedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.topEntryData(keyBytes)
	if err != nil {
		return 0, err
	}
	var record activatedFeaturesRecord
	if err := record.unmarshalBinary(recordBytes); err != nil {
		return 0, err
	}
	return record.activationHeight, nil
}

func (f *features) newestActivationHeight(featureID int16) (uint64, error) {
	defer f.mu.Unlock()
	f.mu.Lock()
	if as, ok := f.activationCache[settings.Feature(featureID)]; ok {
		if as.activated {
			return as.height, nil
		}
		return 0, keyvalue.ErrNotFound
	}
	height, err := withDerivedFinality(featureID, f.newestRecordedActivationHeight)
	if err != nil {
		return 0, err
	}
	f.activationCache[settings.Feature(featureID)] = featureActivationState{activated: true, height: height}
	return height, nil
}

func (f *features) activationHeight(featureID int16) (uint64, error) {
	defer f.mu.Unlock()
	f.mu.Lock()
	if as, ok := f.activationCache[settings.Feature(featureID)]; ok {
		if as.activated {
			return as.height, nil
		}
		return 0, keyvalue.ErrNotFound
	}
	height, err := withDerivedFinality(featureID, f.recordedActivationHeight)
	if err != nil {
		return 0, err
	}
	f.activationCache[settings.Feature(featureID)] = featureActivationState{activated: true, height: height}
	return height, nil
}

func (f *features) printApprovalLog(featureID int16, height uint64) {
	info, ok := f.definedFeaturesInfo[settings.Feature(featureID)]
	if ok {
		slog.Info("Approving feature", "featureID", featureID, "feature", info.Description, "height", height)
	} else {
		slog.Info("Approving UNKNOWN feature", "featureID", featureID, "height", height)
	}
	if !ok || !info.Implemented {
		slog.Warn("WARNING: UNKNOWN/UNIMPLEMENTED feature has been approved on the blockchain!")
		slog.Warn("PLEASE UPDATE THE NODE AS SOON AS POSSIBLE!")
		slog.Warn("OTHERWISE THE NODE WILL BE STOPPED OR FORKED UPON FEATURE ACTIVATION.")
	}
}

func (f *features) approveFeature(featureID int16, r *approvedFeaturesRecord, blockID proto.BlockID) error {
	key := approvedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return err
	}
	recordBytes, err := r.marshalBinary()
	if err != nil {
		return err
	}
	f.printApprovalLog(featureID, r.approvalHeight)
	return f.hs.addNewEntry(approvedFeature, keyBytes, recordBytes, blockID)
}

func (f *features) newestIsApproved(featureID int16) (bool, error) {
	key := approvedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return false, err
	}
	_, err = f.hs.newestTopEntryData(keyBytes)
	if err == keyvalue.ErrNotFound || err == errEmptyHist {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (f *features) isApproved(featureID int16) (bool, error) {
	key := approvedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return false, err
	}
	_, err = f.hs.topEntryData(keyBytes)
	if err == keyvalue.ErrNotFound || err == errEmptyHist {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (f *features) isApprovedAtHeight(featureID int16, height uint64) bool {
	approvalHeight, err := f.approvalHeight(featureID)
	if err == nil && height >= approvalHeight {
		return true
	}
	return false
}

func (f *features) newestApprovalHeight(featureID int16) (uint64, error) {
	key := approvedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.newestTopEntryData(keyBytes)
	if err != nil {
		return 0, err
	}
	var record approvedFeaturesRecord
	if err := record.unmarshalBinary(recordBytes); err != nil {
		return 0, err
	}
	return record.approvalHeight, nil
}

// newestSchedulingApprovalHeight returns the height of the approval that schedules the activation of the feature.
// It differs from newestApprovalHeight for feature 25 only, which is also scheduled by the approval of feature 27.
// The activation window never shrinks, so the earliest approval gives the earliest activation.
func (f *features) newestSchedulingApprovalHeight(featureID int16) (uint64, error) {
	return withDerivedFinality(featureID, f.newestApprovalHeight)
}

func (f *features) approvalHeight(featureID int16) (uint64, error) {
	key := approvedFeaturesKey{featureID: featureID}
	keyBytes, err := key.bytes()
	if err != nil {
		return 0, err
	}
	recordBytes, err := f.hs.topEntryData(keyBytes)
	if err != nil {
		return 0, err
	}
	var record approvedFeaturesRecord
	if err := record.unmarshalBinary(recordBytes); err != nil {
		return 0, err
	}
	return record.approvalHeight, nil
}

// newestVotesForFeatureElection returns the number of votes that approves a feature at the end of the voting window
// at the given height, taking into account the not yet flushed changes.
func (f *features) newestVotesForFeatureElection(height proto.Height) uint64 {
	return f.electionThreshold(height, f.newestIsProvenInferenceActivatedAtHeight(height))
}

// votesForFeatureElection does the same as newestVotesForFeatureElection, but according to the flushed state.
func (f *features) votesForFeatureElection(height proto.Height) uint64 {
	return f.electionThreshold(height, f.isProvenInferenceActivatedAtHeight(height))
}

// electionThreshold returns the number of votes that approves a feature at the end of the voting window at the height.
// From the activation of feature 27 "Proven Inference" it is two thirds of the window, rounded down, but at least 1 and
// not more than the number in the settings. See Scala Blockchain.blocksForFeatureActivation.
func (f *features) electionThreshold(height proto.Height, isProvenInferenceActivated bool) uint64 {
	const (
		thresholdNumerator   = 2
		thresholdDenominator = 3
	)
	configured := f.settings.VotesForFeatureElection(height)
	if !isProvenInferenceActivated {
		return configured
	}
	return min(configured, max(1, f.settings.ActivationWindowSize(height)*thresholdNumerator/thresholdDenominator))
}

// resetVotes sets the stored vote counters to zero.
// It must be called with the ID of the first block of a voting window.
func (f *features) resetVotes(blockID proto.BlockID) error {
	iter, err := f.hs.newNewestTopEntryIterator(featureVote)
	if err != nil {
		return err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	for iter.Next() {
		key := keyvalue.SafeKey(iter)
		// Reset features votes:
		// next voting period starts from scratch.
		newRecord := &votesFeaturesRecord{0}
		newRecordBytes, err := newRecord.marshalBinary()
		if err != nil {
			return err
		}
		if err := f.hs.addNewEntry(featureVote, key, newRecordBytes, blockID); err != nil {
			return err
		}
	}
	return nil
}

// approveFeatures approves the features that have enough votes at the end of the voting window at curHeight.
// The previousVotes are the votes of the window without its last block, the block at curHeight. The lastBlockVotes are
// the features of the last block, and blockID is its ID.
// The stored counters are not used here, see stateManager.votesBeforeLastBlock.
// Features with an activation height in the settings are never approved by votes.
func (f *features) approveFeatures(
	curHeight uint64, previousVotes map[int16]uint64, lastBlockVotes []int16, blockID proto.BlockID,
) error {
	threshold := f.newestVotesForFeatureElection(curHeight)
	// Before feature 27 a feature voted for only in the last block is never approved, even if one vote is enough.
	lastBlockIsEnough := threshold == 1 && f.newestIsProvenInferenceActivatedAtHeight(curHeight)
	votes := votesOfWindow(previousVotes, lastBlockVotes, lastBlockIsEnough)
	for _, featureID := range slices.Sorted(maps.Keys(votes)) {
		if votes[featureID] < threshold || f.isActivatedBySettings(featureID) {
			continue
		}
		alreadyApproved, err := f.newestIsApproved(featureID)
		if err != nil {
			return err
		}
		if alreadyApproved {
			continue
		}
		// Add feature to the list of approved.
		if afErr := f.approveFeature(featureID, &approvedFeaturesRecord{curHeight}, blockID); afErr != nil {
			return afErr
		}
	}
	return nil
}

// isActivatedBySettings reports whether the feature is activated at the sponsored invoke fee fix height regardless of
// the voting. In Scala it is a pre-activated feature with a height above the genesis block. The features activated by
// the genesis block are already approved, so they are not checked here.
func (f *features) isActivatedBySettings(featureID int16) bool {
	return f.settings.SponsoredInvokeFeeFixHeight != 0 &&
		slices.Contains(featuresActivatedAtSponsoredInvokeFeeFixHeight(), settings.Feature(featureID))
}

// votesOfWindow adds the votes of the last block of the voting window to the votes of its previous blocks.
// The result has only the features that can be approved: a feature voted for only in the last block is there only if
// lastBlockIsEnough is true.
// A feature repeated in the last block has one vote there. See Scala RocksDBWriter.featuresApprovedWithBlock.
func votesOfWindow(previousVotes map[int16]uint64, lastBlockVotes []int16, lastBlockIsEnough bool) map[int16]uint64 {
	votes := make(map[int16]uint64, len(previousVotes)+len(lastBlockVotes))
	maps.Copy(votes, previousVotes)
	for i, featureID := range lastBlockVotes {
		if slices.Contains(lastBlockVotes[:i], featureID) {
			continue
		}
		if _, ok := previousVotes[featureID]; ok || lastBlockIsEnough {
			votes[featureID]++
		}
	}
	return votes
}

// activateFeatures activates the approved features with the activation height at curHeight or before it,
// see FunctionalitySettings.FeatureActivationHeight.
// It must be called before the block at curHeight is applied, because the new rules are already valid for that block.
func (f *features) activateFeatures(curHeight uint64, blockID proto.BlockID) error {
	f.clearCache()
	iter, err := f.hs.newNewestTopEntryIterator(approvedFeature)
	if err != nil {
		return err
	}
	defer func() {
		iter.Release()
		if itErr := iter.Error(); itErr != nil {
			slog.Error("Iterator error", logging.Error(itErr))
			panic(itErr)
		}
	}()

	for iter.Next() {
		// Iterate approved features.
		var k approvedFeaturesKey
		if err = k.unmarshal(keyvalue.SafeKey(iter)); err != nil {
			return err
		}
		// Look at the own record: feature 25 activated by feature 27 still needs its record when its own time comes.
		_, err = f.newestRecordedActivationHeight(k.featureID)
		if err == nil {
			continue // Already activated.
		}
		if !isNotFoundInHistoryOrDBErr(err) {
			return err
		}
		approvalHeight, err := f.newestApprovalHeight(k.featureID)
		if err != nil {
			return err
		}
		if curHeight >= f.settings.FeatureActivationHeight(approvalHeight) {
			// Add feature to the list of activated.
			r := &activatedFeaturesRecord{curHeight}
			if err := f.activateFeature(k.featureID, r, blockID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *features) allFeatures() ([]int16, error) {
	iter, err := f.hs.newTopEntryIterator(featureVote)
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

	var list []int16
	for iter.Next() {
		// Iterate the voting list.
		key := keyvalue.SafeKey(iter)
		var k votesFeaturesKey
		if err = k.unmarshal(key); err != nil {
			return nil, err
		}
		list = append(list, k.featureID)
	}
	return list, nil
}

// checkActivatedFeatures returns an error if the flushed state has an activated feature that is unknown or not
// implemented. Such a state was created by another version of the node: this one stops before it stores the activation.
func (f *features) checkActivatedFeatures() (err error) {
	iter, err := f.hs.newTopEntryIterator(activatedFeature)
	if err != nil {
		return err
	}
	defer func() {
		iter.Release()
		err = errors.Join(err, iter.Error())
	}()

	for iter.Next() {
		var k activatedFeaturesKey
		if kErr := k.unmarshal(iter.Key()); kErr != nil {
			return kErr
		}
		if info, ok := f.definedFeaturesInfo[settings.Feature(k.featureID)]; ok && info.Implemented {
			continue
		}
		var r activatedFeaturesRecord
		if rErr := r.unmarshalBinary(iter.Value()); rErr != nil {
			return rErr
		}
		return fmt.Errorf("feature %d activated at height %d is unknown or not implemented in this version of the node: "+
			"update the node or import the blockchain from scratch", k.featureID, r.activationHeight)
	}
	return nil
}

func (f *features) clearCache() {
	f.mu.Lock()
	f.activationCache = make(map[settings.Feature]featureActivationState)
	f.mu.Unlock()
}

// minimalGeneratingBalanceAtHeight returns minimal generating balance at given height and timestamp.
// It checks feature activation using newestIsActivatedAtHeight function.
func (f *features) minimalGeneratingBalanceAtHeight(height proto.Height, ts uint64) uint64 {
	const (
		positiveMinimalGeneratingBalance = 1               // 1 Wavelet.
		initialMinimalGeneratingBalance  = 10_000_00000000 // 10,000 Waves.
		reducedMinimalGeneratingBalance  = 1_000_00000000  // 1,000 Waves.
	)
	if ts < f.settings.MinimalGeneratingBalanceCheckAfterTime {
		return positiveMinimalGeneratingBalance
	}
	if f.newestIsActivatedAtHeight(int16(settings.SmallerMinimalGeneratingBalance), height) {
		return reducedMinimalGeneratingBalance
	}
	return initialMinimalGeneratingBalance
}
