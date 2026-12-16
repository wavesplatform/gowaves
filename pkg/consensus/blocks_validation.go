package consensus

import (
	stderrs "errors"
	"fmt"
	"slices"

	"github.com/mr-tron/base58"
	"github.com/pkg/errors"

	"github.com/wavesplatform/gowaves/pkg/crypto"
	"github.com/wavesplatform/gowaves/pkg/errs"
	"github.com/wavesplatform/gowaves/pkg/proto"
	"github.com/wavesplatform/gowaves/pkg/settings"
	"github.com/wavesplatform/gowaves/pkg/types"
)

// Maximum forward offset (to the future) for block timestamps.
// In milliseconds.
const maxTimeDrift = 100

// Limits of the block header fields, see Scala `Block` and `Validators.validateBlock`.
const (
	maxFeaturesInBlock           = 64
	generationSignatureLength    = crypto.DigestSize // NXT generation signature of legacy blocks.
	generationVRFSignatureLength = crypto.ProofSize  // VRF proof of protobuf blocks.
)

// Invalid blocks that are already in blockchain.
var mainNetInvalidBlocks = map[string]uint64{
	"2GNCYVy7k3kEPXzz12saMtRDeXFKr8cymVsG8Yxx3sZZ75eHj9csfXnGHuuJe7XawbcwjKdifUrV1uMq4ZNCWPf1": 812608,
	"5uZoDnRKeWZV9Thu2nvJVZ5dBvPB7k2gvpzFD618FMXCbBVBMN2rRyvKBZBhAGnGdgeh2LXEeSr9bJqruJxngsE7": 813207,
}

func isInvalidMainNetBlock(blockID proto.BlockID, height uint64) bool {
	if h, ok := mainNetInvalidBlocks[blockID.String()]; ok {
		return h == height
	}
	return false
}

type stateInfoProvider interface {
	HeaderByHeight(height uint64) (*proto.BlockHeader, error)
	NewestHitSourceAtHeight(height uint64) ([]byte, error)
	NewestMinerGeneratingBalance(header *proto.BlockHeader, height proto.Height) (uint64, error)
	NewestIsActiveAtHeight(featureID int16, height proto.Height) (bool, error)
	NewestIsProvenInferenceActiveAtHeight(height proto.Height) (bool, error)
	NewestActivationHeight(featureID int16) (uint64, error)
	NewestAccountHasScript(addr proto.WavesAddress) (bool, error)
	NewestMinimalGeneratingBalanceAtHeight(height proto.Height, timestamp uint64) uint64
}

type Validator struct {
	state       stateInfoProvider
	settings    *settings.BlockchainSettings
	startHeight uint64
	// Headers to validate.
	headers []proto.BlockHeader
	ntpTime types.Time
}

func NewValidator(state stateInfoProvider, settings *settings.BlockchainSettings, tm types.Time) *Validator {
	return &Validator{
		state:    state,
		settings: settings,
		ntpTime:  tm,
	}
}

func (cv *Validator) fairPosActivated(height uint64) (bool, error) {
	return cv.state.NewestIsActiveAtHeight(int16(settings.FairPoS), height)
}

func (cv *Validator) blockV5Activated(height uint64) (bool, error) {
	return cv.state.NewestIsActiveAtHeight(int16(settings.BlockV5), height)
}

func (cv *Validator) rideV6Activated(height uint64) (bool, error) {
	return cv.state.NewestIsActiveAtHeight(int16(settings.RideV6), height)
}

func (cv *Validator) finalityActivated(height uint64) (bool, error) {
	return cv.state.NewestIsActiveAtHeight(int16(settings.DeterministicFinality), height)
}

func (cv *Validator) posAlgo(height uint64) (PosCalculator, error) {
	fair, err := cv.fairPosActivated(height)
	if err != nil {
		return nil, err
	}
	if fair {
		blockV5, err := cv.blockV5Activated(height)
		if err != nil {
			return nil, err
		}
		if blockV5 {
			return NewFairPosCalculator(cv.settings.DelayDelta, cv.settings.MinBlockTime), nil
		}
		return FairPosCalculatorV1, nil
	}
	return &nxtPosCalculator{}, nil
}

func (cv *Validator) generationSignatureProvider(height uint64) (GenerationSignatureProvider, error) {
	vrf, err := cv.state.NewestIsActiveAtHeight(int16(settings.BlockV5), height)
	if err != nil {
		return nil, err
	}
	if vrf {
		return VRFGenerationSignatureProvider, nil
	}
	return NXTGenerationSignatureProvider, nil
}

func (cv *Validator) headerByHeight(height uint64) (*proto.BlockHeader, error) {
	if height <= cv.startHeight {
		return cv.state.HeaderByHeight(height)
	}
	return &cv.headers[height-cv.startHeight-1], nil
}

func (cv *Validator) GenerateHitSource(height uint64, header proto.BlockHeader) ([]byte, error) {
	hs, _, _, _, err := cv.generateAndCheckNextHitSource(height, &header)
	if err != nil {
		return nil, err
	}
	return hs, nil
}

// ShouldIncludeNewBlockFieldsOfLightNodeFeature checks if new block fields
// can be included after LightNode feature activation in the context of current state.
func (cv *Validator) ShouldIncludeNewBlockFieldsOfLightNodeFeature(blockHeight proto.Height) (bool, error) {
	activated, err := cv.state.NewestIsActiveAtHeight(int16(settings.LightNode), blockHeight)
	if err != nil {
		return false, err
	}
	if !activated {
		return false, nil
	}
	activationHeight, err := cv.state.NewestActivationHeight(int16(settings.LightNode))
	if err != nil {
		return false, err
	}
	newBlockFieldsAllowedHeight := activationHeight + cv.settings.LightNodeBlockFieldsAbsenceInterval
	return blockHeight >= newBlockFieldsAllowedHeight, nil
}

func (cv *Validator) ValidateHeaderBeforeBlockApplying(
	newestHeader *proto.BlockHeader,
	blockchainHeight proto.Height,
) error {
	blockHeight := blockchainHeight + 1
	if err := cv.validateMinerAccount(newestHeader, blockHeight); err != nil {
		return errors.Wrap(err, "miner account validation failed")
	}
	if orig, challenged := newestHeader.OriginalHeader(); challenged {
		if err := cv.validateMinerAccount(orig, blockHeight); err != nil {
			return errors.Wrap(err, "miner account validation of challenged block failed")
		}
	}
	if err := cv.validateHeaderFields(newestHeader, blockHeight); err != nil {
		return errors.Wrap(err, "block header validation failed")
	}
	if err := cv.validateLightNodeBlockFields(newestHeader, blockHeight); err != nil {
		return errors.Wrap(err, "light node block fields validation failed")
	}
	if err := cv.validateFinalizationVoting(newestHeader, blockHeight); err != nil {
		return errors.Wrap(err, "finalization voting validation failed")
	}
	if orig, challenged := newestHeader.OriginalHeader(); challenged {
		if err := cv.validateFinalizationVoting(orig, blockHeight); err != nil {
			return errors.Wrap(err, "finalization voting validation of challenged block failed")
		}
	}
	return nil
}

func (cv *Validator) ValidateHeadersBatch(headers []proto.BlockHeader, startHeight proto.Height) error {
	cv.startHeight = startHeight
	cv.headers = headers
	for i := range headers {
		header := &headers[i] // prevent implicit memory aliasing in for loop

		height := startHeight + uint64(i)
		parent, err := cv.headerByHeight(height)
		if err != nil {
			return errors.Wrap(err, "failed to retrieve block's parent")
		}
		var greatGrandParent *proto.BlockHeader
		if height > 2 {
			greatGrandParent, err = cv.headerByHeight(height - 2)
			if err != nil {
				return errors.Wrap(err, "failed to retrieve block's great grandparent")
			}
		}
		if vErr := cv.validateHeader(height, header, parent, greatGrandParent); vErr != nil {
			return vErr
		}
		// The Scala node applies the same rules to the original block of a challenge (`processBlockWithChallenge`).
		if orig, challenged := header.OriginalHeader(); challenged {
			if idErr := orig.GenerateBlockID(cv.settings.AddressSchemeCharacter); idErr != nil {
				return errors.Wrapf(idErr, "failed to generate ID of block challenged by block '%s'", header.ID.String())
			}
			if vErr := cv.validateHeader(height, orig, parent, greatGrandParent); vErr != nil {
				return errors.Wrapf(vErr, "invalid challenged block of block '%s'", header.ID.String())
			}
		}
	}
	return nil
}

// validateHeader checks that the block was mined fairly. The height is the height of its parent.
func (cv *Validator) validateHeader(height uint64, header, parent, greatGrandParent *proto.BlockHeader) error {
	if err := cv.validateGeneratorSignatureAndBlockDelay(height, header); err != nil {
		return errors.Wrapf(err, "generator signature validation failed for block '%s'", header.ID.String())
	}
	if err := cv.validateBlockTimestamp(header); err != nil {
		return errors.Wrapf(err, "timestamp validation failed for block '%s'", header.ID.String())
	}
	if err := cv.validateBaseTarget(height, header, parent, greatGrandParent); err != nil {
		return errors.Wrapf(err, "base target validation failed at height %d for block '%s'", height, header.ID.String())
	}
	if err := cv.validateBlockVersion(header, height); err != nil {
		return errors.Wrapf(err, "version validation failed for block '%s'", header.ID.String())
	}
	return nil
}

func (cv *Validator) validateGeneratingBalance(header *proto.BlockHeader, balance, height uint64) error {
	mgb := cv.state.NewestMinimalGeneratingBalanceAtHeight(height, header.Timestamp)
	if balance < mgb {
		return errors.Errorf(
			"generator's generating balance is less than required for generation: expected %d, found %d",
			mgb, balance,
		)
	}
	return nil
}

// minerGenerationBalance returns generation balance of the generator of the block.
// The height passed here is a height of the state.
func (cv *Validator) minerGeneratingBalance(height uint64, header *proto.BlockHeader) (uint64, error) {
	return cv.state.NewestMinerGeneratingBalance(header, height)
}

func (cv *Validator) validBlockVersionAtHeight(blockchainHeight uint64) (proto.BlockVersion, error) {
	blockRewardActivated, err := cv.state.NewestIsActiveAtHeight(int16(settings.BlockReward), blockchainHeight)
	if err != nil {
		return proto.GenesisBlockVersion, errors.Wrap(err, "IsActiveAtHeight failed")
	}
	blockHeight := blockchainHeight + 1
	blockV5Activated, err := cv.state.NewestIsActiveAtHeight(int16(settings.BlockV5), blockHeight)
	if err != nil {
		return proto.GenesisBlockVersion, errors.Wrap(err, "IsActiveAtHeight failed")
	}
	if blockV5Activated {
		return proto.ProtobufBlockVersion, nil
	} else if blockRewardActivated {
		return proto.RewardBlockVersion, nil
	} else if blockchainHeight > cv.settings.BlockVersion3AfterHeight {
		return proto.NgBlockVersion, nil
	} else if blockchainHeight > 0 {
		return proto.PlainBlockVersion, nil
	}
	return proto.GenesisBlockVersion, nil
}

func (cv *Validator) validateBlockVersion(block *proto.BlockHeader, blockchainHeight uint64) error {
	validVersion, err := cv.validBlockVersionAtHeight(blockchainHeight)
	if err != nil {
		return err
	}
	if block.Version > proto.PlainBlockVersion && blockchainHeight <= cv.settings.BlockVersion3AfterHeight {
		return errs.NewBlockValidationError(fmt.Sprintf("block version 3 or higher can only appear at height greater than %v", cv.settings.BlockVersion3AfterHeight))
	}
	if block.Version < validVersion {
		return errs.NewBlockValidationError(fmt.Sprintf("block version %v is less than valid version %v for height %v", block.Version, validVersion, blockchainHeight))
	}
	return nil
}

func (cv *Validator) validateMinerAccount(block *proto.BlockHeader, blockHeight proto.Height) error {
	rideV6Activated, err := cv.rideV6Activated(blockHeight)
	if err != nil {
		return errors.Wrap(err, "failed to validate miner address")
	}
	minerAddr, err := proto.NewAddressFromPublicKey(cv.settings.AddressSchemeCharacter, block.GeneratorPublicKey)
	if err != nil {
		return errors.Wrapf(err, "failed to get miner address from pub key %q", block.GeneratorPublicKey.String())
	}
	blockMinerHasScript, err := cv.state.NewestAccountHasScript(minerAddr)
	if err != nil {
		return errors.Wrapf(err, "failed to determine miner account has script for addr %q", minerAddr)
	}
	if !rideV6Activated && blockMinerHasScript {
		return errors.New("mining with scripted account isn't allowed before feature 17 (RideV6) activation")
	}
	return nil
}

func (cv *Validator) enrichLightNodeBlockFieldsValidationError(origErr error, blockHeight proto.Height) error {
	if origErr == nil {
		return nil
	}
	activated, err := cv.state.NewestIsActiveAtHeight(int16(settings.LightNode), blockHeight)
	if err != nil {
		return stderrs.Join(origErr, errors.Wrapf(err,
			"failed to check if LightNode feature is activated at height %d", blockHeight,
		))
	}
	if !activated {
		return errors.Wrapf(origErr, "LightNode feature is not activated at height %d", blockHeight)
	}
	activationHeight, err := cv.state.NewestActivationHeight(int16(settings.LightNode))
	if err != nil {
		return stderrs.Join(origErr, errors.Wrap(err, "failed to get activation height of LightNode feature"))
	}
	newBlockFieldsAllowedHeight := activationHeight + cv.settings.LightNodeBlockFieldsAbsenceInterval
	if blockHeight < newBlockFieldsAllowedHeight {
		return errors.Wrapf(origErr,
			"for height %d absence interval %d is not passed yet since LightNode activation at height %d",
			blockHeight, cv.settings.LightNodeBlockFieldsAbsenceInterval, activationHeight,
		)
	}
	return origErr
}

func (cv *Validator) validateLightNodeBlockFields(blockHeader *proto.BlockHeader, blockHeight proto.Height) error {
	newFieldsShouldBeIncluded, lnErr := cv.ShouldIncludeNewBlockFieldsOfLightNodeFeature(blockHeight)
	if lnErr != nil {
		return errors.Wrapf(lnErr, "failed to check if new block fields should be included at height %d", blockHeight)
	}
	_, hasStateHash := blockHeader.GetStateHash()
	_, hasChallengedHeader := blockHeader.GetChallengedHeader()
	if !newFieldsShouldBeIncluded && (hasStateHash || hasChallengedHeader) {
		err := errors.Errorf("new block fields of light node feature are not allowed at block height %d", blockHeight)
		return cv.enrichLightNodeBlockFieldsValidationError(err, blockHeight)
	}
	if newFieldsShouldBeIncluded && !hasStateHash { // don't check challenged header, because it is not required
		err := errors.Errorf("new block fields of light node feature should be included at block height %d", blockHeight)
		return cv.enrichLightNodeBlockFieldsValidationError(err, blockHeight)
	}
	return nil
}

func (cv *Validator) checkTargetLimit(height, target uint64) error {
	fair, err := cv.fairPosActivated(height)
	if err != nil {
		return err
	}
	if !fair {
		return nil
	}
	if target >= cv.settings.MaxBaseTarget {
		return errors.New("base target is greater than maximum value from blockchain settings")
	}
	return nil
}

func (cv *Validator) validateBaseTarget(height uint64, header, parent, greatGrandParent *proto.BlockHeader) error {
	if err := cv.checkTargetLimit(height, header.BaseTarget); err != nil {
		return err
	}
	pos, err := cv.posAlgo(height)
	if err != nil {
		return err
	}
	greatGrandParentTimestamp := uint64(0)
	if greatGrandParent != nil {
		greatGrandParentTimestamp = greatGrandParent.Timestamp
	}
	expectedTarget, err := pos.CalculateBaseTarget(
		cv.settings.AverageBlockDelaySeconds,
		height,
		parent.BaseTarget,
		parent.Timestamp,
		greatGrandParentTimestamp,
		header.Timestamp,
	)
	if err != nil {
		return err
	}
	if expectedTarget != header.BaseTarget {
		return errors.Errorf("declared base target %d does not match calculated base target %d", header.BaseTarget, expectedTarget)
	}
	return nil
}

func (cv *Validator) generateAndCheckNextHitSource(height uint64, header *proto.BlockHeader) ([]byte, PosCalculator, GenerationSignatureProvider, bool, error) {
	pos, err := cv.posAlgo(height)
	if err != nil {
		return nil, nil, nil, false, errors.Wrapf(err, "failed to generate hit source")
	}
	gsp, err := cv.generationSignatureProvider(height + 1)
	if err != nil {
		return nil, nil, nil, false, errors.Wrap(err, "failed to generate hit source")
	}
	vrf, err := cv.state.NewestIsActiveAtHeight(int16(settings.BlockV5), height+1)
	if err != nil {
		return nil, nil, nil, false, errors.Wrap(err, "failed to generate hit source")
	}
	// Unlike BlockV5, the activation is checked at the height of the parent, as in Scala `PoSSelector`.
	denyWeakKey, err := cv.rideV6Activated(height)
	if err != nil {
		return nil, nil, nil, false, errors.Wrap(err, "failed to generate hit source")
	}
	if vrf {
		refGenSig, err := cv.state.NewestHitSourceAtHeight(pos.HeightForHit(height))
		if err != nil {
			return nil, nil, nil, false, errors.Wrap(err, "failed to generate hit source")
		}
		ok, hs, err := gsp.VerifyGenerationSignature(header.GeneratorPublicKey, refGenSig, header.GenSignature, denyWeakKey)
		if err != nil {
			return nil, nil, nil, false, errors.Wrap(err, "failed to validate hit source")
		}
		if !ok {
			return nil, nil, nil, false, errors.Errorf("invalid hit source '%s' of block '%s' at height %d (ref gen-sig '%s'), with vrf",
				header.GenSignature.String(), header.ID.String(), height, base58.Encode(refGenSig))
		}
		return hs, pos, gsp, vrf, nil
	}
	refGenSig, err := cv.state.NewestHitSourceAtHeight(height)
	if err != nil {
		return nil, nil, nil, false, errors.Wrap(err, "failed to generate hit source")
	}
	ok, hs, err := gsp.VerifyGenerationSignature(header.GeneratorPublicKey, refGenSig, header.GenSignature, denyWeakKey)
	if err != nil {
		return nil, nil, nil, false, errors.Wrap(err, "failed to validate hit source")
	}
	if !ok {
		return nil, nil, nil, false, errors.Errorf(
			"invalid hit source '%s' of block '%s' at height %d (ref gen-sig '%s'), without vrf",
			header.GenSignature.String(), header.ID.String(), height, base58.Encode(refGenSig),
		)
	}
	return hs, pos, gsp, vrf, nil
}

func (cv *Validator) validateGeneratorSignatureAndBlockDelay(height uint64, header *proto.BlockHeader) error {
	hitSource, pos, gsp, isVRF, err := cv.generateAndCheckNextHitSource(height, header)
	if err != nil {
		return errors.Wrap(err, "failed to validate generation signature")
	}
	if !isVRF {
		prevHitSource, err := cv.state.NewestHitSourceAtHeight(pos.HeightForHit(height))
		if err != nil {
			return errors.Wrap(err, "failed to validate generation signature at height")
		}
		hitSource, err = gsp.HitSource(header.GeneratorPublicKey, prevHitSource)
		if err != nil {
			return errors.Wrap(err, "failed to validate generation signature")
		}
	}
	if cv.settings.Type == settings.MainNet && isInvalidMainNetBlock(header.BlockID(), height) {
		return nil
	}
	parent, err := cv.headerByHeight(height)
	if err != nil {
		return errors.Wrapf(err, "failed to get parent by height %d", height)
	}
	generatingBalance, err := cv.minerGeneratingBalance(height, header)
	if err != nil {
		return errors.Wrap(err, "failed to get effective balance")
	}
	if gbErr := cv.validateGeneratingBalance(header, generatingBalance, height); gbErr != nil {
		return errors.Wrapf(gbErr, "invalid generating balance at height %d", height)
	}
	hit, err := GenHit(hitSource)
	if err != nil {
		return err
	}
	delay, err := pos.CalculateDelay(hit, parent.BaseTarget, generatingBalance)
	if err != nil {
		return errors.Wrap(err, "failed to calculate valid block delay")
	}
	minTimestamp := parent.Timestamp + delay
	if header.Timestamp < minTimestamp {
		return errors.Errorf(
			"block '%s' at %d: invalid block timestamp %d: less than min valid timestamp %d (hit source %s)",
			header.ID.String(), height, header.Timestamp, minTimestamp, base58.Encode(hitSource),
		)
	}
	return nil
}

func (cv *Validator) validateBlockTimestamp(header *proto.BlockHeader) error {
	currentTimestamp := proto.NewTimestampFromTime(cv.ntpTime.Now())
	if int64(header.Timestamp)-int64(currentTimestamp) > maxTimeDrift {
		return errors.Errorf(
			"block from future error: block's timestamp is too far in the future, current timestamp %d, received %d, maxTimeDrift %d, delta %d",
			currentTimestamp,
			header.Timestamp,
			maxTimeDrift,
			header.Timestamp-currentTimestamp)
	}
	return nil
}

// validateFinalizationVoting checks that a block has finalization voting field only after activation of Deterministic
// Finality feature. Also, it checks that finalization voting doesn't have any duplications.
func (cv *Validator) validateFinalizationVoting(header *proto.BlockHeader, height uint64) error {
	finalityActive, err := cv.finalityActivated(height)
	if err != nil {
		return fmt.Errorf("failed to validate finalization voting header at height %d: %w", height, err)
	}
	voting, hasVoting := header.GetFinalizationVoting()
	if !finalityActive && hasVoting {
		return fmt.Errorf("block '%s' at height %d has non-empty finalization voting but Deterministic Finality "+
			"feature is not activated", header.BlockID().String(), height)
	}
	if hasVoting && voting.IsEmpty() { // Scala node rejects a voting without any fields, it differs from no voting.
		return fmt.Errorf("block '%s' at height %d has empty finalization voting", header.BlockID().String(), height)
	}
	if len(voting.ConflictEndorsements) > cv.settings.MaxEndorsements {
		return fmt.Errorf("block '%s' at height %d has more than %d conflicting endorsements",
			header.BlockID().String(), height, cv.settings.MaxEndorsements)
	}
	if len(voting.EndorserIndexes) > cv.settings.MaxEndorsements {
		return fmt.Errorf("block '%s' at height %d has more than %d endorsements",
			header.BlockID().String(), height, cv.settings.MaxEndorsements)
	}
	return voting.Validate()
}

// validateHeaderFields applies the checks of Scala `Validators.validateBlock` to the block header if the
// Finality Improvements rules are on at the block height. Before that, protobuf blocks were accepted without them.
// A challenging block is checked twice, as Scala does: by itself and as the original block restored from its
// challenged header.
// The checks are applied on block appending only, blocks read back from the storage are not revalidated,
// so a block accepted before the activation still loads, rolls back and is served to peers.
func (cv *Validator) validateHeaderFields(header *proto.BlockHeader, blockHeight proto.Height) error {
	activated, err := cv.state.NewestIsProvenInferenceActiveAtHeight(blockHeight)
	if err != nil {
		return fmt.Errorf("failed to check Finality Improvements rules at height %d: %w", blockHeight, err)
	}
	if !activated {
		return nil
	}
	if vErr := validateBlockHeaderFields(header); vErr != nil {
		return vErr
	}
	if orig, challenged := header.OriginalHeader(); challenged {
		if vErr := validateBlockHeaderFields(orig); vErr != nil {
			return fmt.Errorf("invalid challenged block header: %w", vErr)
		}
	}
	return nil
}

// validateBlockHeaderFields is the counterpart of Scala `Validators.validateBlock`.
// Some of its checks are guaranteed by the fixed-size Go types of the header fields:
//   - reference length: proto.BlockID holds either a signature (64 bytes) or a digest (32 bytes),
//     the only lengths Scala accepts;
//   - generator public key length: crypto.PublicKey is always 32 bytes;
//   - state hash length: crypto.Digest is always 32 bytes.
func validateBlockHeaderFields(header *proto.BlockHeader) error {
	genSigLength := generationSignatureLength
	if header.Version >= proto.ProtobufBlockVersion {
		genSigLength = generationVRFSignatureLength
	}
	if l := len(header.GenSignature); l != genSigLength {
		return fmt.Errorf("incorrect generation signature length %d, expected %d", l, genSigLength)
	}
	if header.Version <= proto.PlainBlockVersion && len(header.Features) > 0 {
		return fmt.Errorf("block version %d could not contain feature votes", header.Version)
	}
	if hasDuplicates(header.Features) {
		return errors.New("duplicates in feature votes")
	}
	if header.Version >= proto.ProtobufBlockVersion && !slices.IsSorted(header.Features) {
		return errors.New("unsorted feature votes")
	}
	if len(header.Features) > maxFeaturesInBlock {
		return fmt.Errorf("block could not contain more than %d feature votes", maxFeaturesInBlock)
	}
	return nil
}

func hasDuplicates(features []int16) bool {
	seen := make(map[int16]struct{}, len(features))
	for _, f := range features {
		if _, ok := seen[f]; ok {
			return true
		}
		seen[f] = struct{}{}
	}
	return false
}
