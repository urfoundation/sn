//go:build linux || darwin

package validator

// The production V2 intent owner consumes the complete retained transcript
// through the real runtime replay owner. Legacy constructors remain legacy;
// no artifact-supplied bindings or caller-built verdict authorizes a write.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/centrifuge/go-substrate-rpc-client/v4/types"
	"golang.org/x/sys/unix"
)

type releaseIntentV2Owner struct {
	ctx     context.Context
	runtime *releaseRuntimeV2
	active  atomic.Bool
	fault   error
	// Invocation authority comes only from the validated retained startup owner.
	provisionalEpochGaps bool
	historyAdoption      *releaseHistoryAdoptionV2
	nativeGapBridge      *releaseNativeGapBridgeV2
	productionPrepared   *ownerRecyclePreparedAuthorization
	// Fault observers run after physical reference operations, never instead.
	referenceReadHooks releaseMeasurementInputV2ReadHooks
	// The retained prefix this process has already completely verified.
	verified *releaseIntentV2VerifiedHistory
	// Each reused entry's file identities, by entry digest, as the last
	// complete read hashed them.
	retainedFiles map[[32]byte]releaseIntentV2RetainedFiles
}

type releaseIntentV2Read struct {
	file        *steeringIntentFile
	custody     *releaseEvidenceV2StartupReferences
	encoded     []byte
	lastBytes   []byte
	lastOptions ReleaseMeasurementV2Options
	// The logical history the read verified, sealed segments first, and its
	// intent digest chain.
	all     []*SteeringIntent
	digests [][32]byte
}

const releaseIntentV2Marker = ".steering-intents-v2-pending"
const releaseIntentV2Candidate = ".steering-intents-v2-next"

func (self *IntentStore) acquireV2(ctx context.Context) (func(), error) {
	if ctx == nil || self == nil || self.v2 == nil || self.v2.runtime == nil {
		return nil, errors.New("V2 intent operation owner is absent")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !self.v2.active.CompareAndSwap(false, true) {
		return nil, errors.New("V2 intent operation is already owned")
	}
	release := func() { self.v2.active.Store(false) }
	if self.v2.fault != nil {
		release()
		return nil, self.v2.fault
	}
	return release, nil
}

// The entry checks the custody it acquires; its caller checks the whole set
// before using the verdict, so a history read stays linear in its entries.
func (self *IntentStore) readMeasurementV2(ctx context.Context, custody *releaseEvidenceV2StartupReferences, intent *SteeringIntent) (*ReleaseMeasurementArtifact, *VerifiedReleaseMeasurement, []byte, ReleaseMeasurementV2Options, error) {
	runtime, bounds := self.v2.runtime, self.v2.runtime.cfg.EvidenceV2.Bounds
	nativeCopy := *runtime.native
	native := &nativeCopy
	var options ReleaseMeasurementV2Options
	entryOwnerIndex := len(custody.owners)
	decisionCfg, err := productionConfigForIntent(&runtime.cfg, intent)
	if err != nil {
		return nil, nil, nil, options, err
	}
	measurement, err := runtime.history.readContentReference(ctx, custody, intent.MeasurementArtifactPath, intent.MeasurementArtifactHash, intent.MeasurementArtifactSize, bounds.MaxArtifactBytes, false)
	if err != nil {
		return nil, nil, nil, options, err
	}
	envelopeBytes, err := runtime.history.readContentReference(ctx, custody, intent.MeasurementEnvelopePath, intent.MeasurementEnvelopeHash, intent.MeasurementEnvelopeSize, bounds.MaxControlBytes, true)
	if err != nil {
		return nil, nil, nil, options, err
	}
	artifact, err := decodeReleaseMeasurementV2Bytes(ctx, measurement, bounds.MaxArtifactBytes, bounds.MaxOperators)
	if err != nil {
		return nil, nil, nil, options, err
	}
	options, err = runtime.measurementOptionsForIntent(ctx, intent, artifact)
	if err != nil {
		return nil, nil, nil, options, err
	}
	envelope, err := DecodeReleaseMeasurementEnvelopeV2(ctx, envelopeBytes, bounds.MaxControlBytes)
	if err != nil {
		return nil, nil, nil, options, err
	}
	sourceHash, err := releaseIntentNativeSourceHash(ctx, measurement, intent)
	if err != nil {
		return nil, nil, nil, options, err
	}
	if intent.Prepared == nil || intent.Prepared.SourceCommitment == nil || intent.Prepared.SourceCommitment.Hash != releaseHex32(sourceHash) {
		return nil, nil, nil, options, errors.New("V2 intent lacks its exact pre-Prepared native source commitment")
	}
	hotkey := runtime.hotkey.PublicKey()
	if intent.Prepared.HotkeyHex != releaseHex32(hotkey) {
		return nil, nil, nil, options, errors.New("V2 prepared hotkey differs from independently owned validator identity")
	}
	_, verified, err := VerifyReleaseMeasurementEnvelopeV2(ctx, envelope, measurement, hotkey, intent.SelfUID, intent.Prepared.ExtrinsicHash, options)
	if err != nil {
		return nil, nil, nil, options, err
	}
	var productionStage *ownerRecycleProductionStage
	if isOwnerRecycleProductionConfig(&runtime.cfg) {
		productionOptions, err := runtime.measurementReplayOptionsV2(ctx, options, "intent-owner-recycle")
		if err != nil {
			return nil, nil, nil, options, err
		}
		productionStage, err = prepareOwnerRecycleProductionDecision(ctx, decisionCfg, native, runtime.chain, measurement, artifact, verified.Decision, productionOptions)
		if err != nil {
			return nil, nil, nil, options, err
		}
	}
	verified.Decision, err = verifyOwnerRecycleProductionIntent(ctx, decisionCfg, productionStage, intent, measurement, artifact, verified.Decision)
	if err != nil {
		return nil, nil, nil, options, err
	}
	if err := VerifyReleaseMeasurementIntent(intent, artifact, verified.Decision); err != nil {
		return nil, nil, nil, options, err
	}
	if intent.Prepared.Netuid != intent.Netuid || intent.Prepared.SubnetEpoch != intent.SubnetEpoch || !slices.Equal(intent.Prepared.UIDs, intent.UIDs) {
		return nil, nil, nil, options, errors.New("V2 prepared vector differs from the independently replayed decision")
	}
	if err := authenticateReleaseNativeSourceReferenceV2(ctx, native, &runtime.cfg, intent, artifact); err != nil {
		return nil, nil, nil, options, err
	}
	preparedHash, err := types.NewHashFromHexString(intent.Prepared.PreparedAtBlockHash)
	if err != nil {
		return nil, nil, nil, options, err
	}
	if err := authenticateHistoricalNativeRuntimeAtContext(ctx, native, decisionCfg, preparedHash); err != nil {
		return nil, nil, nil, options, err
	}
	if err := native.ValidatePreparedSourceWeightsContext(ctx, intent.Prepared, verified.Decision.UIDs, verified.Decision.Scores, releaseSubmitOptions(decisionCfg)); err != nil {
		return nil, nil, nil, options, err
	}
	if err := errors.Join(custody.checkSince(entryOwnerIndex), ctx.Err()); err != nil {
		return nil, nil, nil, options, err
	}
	if err := self.retainOwnerRecyclePreparedAuthorization(intent); err != nil {
		return nil, nil, nil, options, err
	}
	return artifact, verified.Decision, measurement, options, nil
}

// An entry this process already verified completely keeps its native, source,
// envelope and replay verdict. Its retained files are still owned through the
// same custody and must still match the hashes its unchanged bytes pin, and
// its local source commitment and hotkey are checked again. The artifact is
// decoded only when the caller needs its fields: the hash already pins the
// exact bytes that decoded before, and decoding every retained artifact on
// every steering poll costs time that grows with the whole history. For the
// same reason the entry checks only the custody it acquires.
//
// For the same reason again, when the caller needs neither the artifact nor
// its bytes, files whose custody identities equal those of the last read that
// hashed them in full (retained, for this entry digest) are owned without their
// bytes. The identity covers device, inode, links, mode, owner, size and the
// change and modification times, so a write, replacement or relink changes
// it and the files are read and hashed again, and every later custody check
// refuses any change to the identity owned here. The source commitment hashes
// those unchanged bytes with the entry's own proof, which the digest binds.
// The identities read in full are returned when custody owns both files.
func (self *IntentStore) readVerifiedMeasurementV2(ctx context.Context, custody *releaseEvidenceV2StartupReferences, intent *SteeringIntent, retained *releaseIntentV2RetainedFiles, decode, keepMeasurement bool) (*ReleaseMeasurementArtifact, []byte, *releaseIntentV2RetainedFiles, error) {
	runtime, bounds := self.v2.runtime, self.v2.runtime.cfg.EvidenceV2.Bounds
	entryOwnerIndex := len(custody.owners)
	finish := func() error {
		if intent.Prepared == nil || intent.Prepared.HotkeyHex != releaseHex32(runtime.hotkey.PublicKey()) {
			return errors.New("V2 prepared hotkey differs from independently owned validator identity")
		}
		if err := errors.Join(custody.checkSince(entryOwnerIndex), ctx.Err()); err != nil {
			return err
		}
		return self.retainOwnerRecyclePreparedAuthorization(intent)
	}
	if retained != nil && !decode && !keepMeasurement {
		artifactState, err := runtime.history.observeContentReference(ctx, custody, intent.MeasurementArtifactPath, intent.MeasurementArtifactHash, intent.MeasurementArtifactSize, bounds.MaxArtifactBytes, false)
		if err != nil {
			return nil, nil, nil, err
		}
		envelopeState, err := runtime.history.observeContentReference(ctx, custody, intent.MeasurementEnvelopePath, intent.MeasurementEnvelopeHash, intent.MeasurementEnvelopeSize, bounds.MaxControlBytes, true)
		if err != nil {
			return nil, nil, nil, err
		}
		if (releaseIntentV2RetainedFiles{artifact: artifactState, envelope: envelopeState}) == *retained {
			if err := finish(); err != nil {
				return nil, nil, nil, err
			}
			return nil, nil, retained, nil
		}
		// The full read below charges both files once more, so each file is
		// charged once against the history allowance, as without this reuse.
		custody.remaining += uint64(artifactState.size) + uint64(envelopeState.size)
	}
	fileOwnerIndex := len(custody.owners)
	measurement, err := runtime.history.readContentReference(ctx, custody, intent.MeasurementArtifactPath, intent.MeasurementArtifactHash, intent.MeasurementArtifactSize, bounds.MaxArtifactBytes, false)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err := runtime.history.readContentReference(ctx, custody, intent.MeasurementEnvelopePath, intent.MeasurementEnvelopeHash, intent.MeasurementEnvelopeSize, bounds.MaxControlBytes, true); err != nil {
		return nil, nil, nil, err
	}
	var artifact *ReleaseMeasurementArtifact
	if decode {
		if artifact, err = decodeReleaseMeasurementV2Bytes(ctx, measurement, bounds.MaxArtifactBytes, bounds.MaxOperators); err != nil {
			return nil, nil, nil, err
		}
	}
	sourceHash, err := releaseIntentNativeSourceHash(ctx, measurement, intent)
	if err != nil {
		return nil, nil, nil, err
	}
	if intent.Prepared == nil || intent.Prepared.SourceCommitment == nil || intent.Prepared.SourceCommitment.Hash != releaseHex32(sourceHash) {
		return nil, nil, nil, errors.New("V2 intent lacks its exact pre-Prepared native source commitment")
	}
	if err := finish(); err != nil {
		return nil, nil, nil, err
	}
	var hashed *releaseIntentV2RetainedFiles
	if owners := custody.owners[fileOwnerIndex:]; len(owners) == 2 && owners[0].witness != nil && owners[1].witness != nil {
		hashed = &releaseIntentV2RetainedFiles{artifact: *owners[0].witness, envelope: *owners[1].witness}
	}
	return artifact, measurement, hashed, nil
}

func (self *IntentStore) readV2(ctx context.Context) (result *releaseIntentV2Read, resultErr error) {
	self.v2.productionPrepared = nil
	bounds := self.v2.runtime.cfg.EvidenceV2.Bounds
	result = &releaseIntentV2Read{file: &steeringIntentFile{Schema: steeringIntentSchema}, custody: &releaseEvidenceV2StartupReferences{remaining: bounds.MaxHistoryBytes, readHooks: self.v2.referenceReadHooks}}
	defer func() {
		if resultErr != nil {
			// Entries grant the prepared authorization as each one verifies; only
			// a read whose whole custody passes keeps it.
			self.v2.productionPrepared = nil
			resultErr = errors.Join(resultErr, result.custody.close())
			result = nil
		}
	}()
	encoded, err := result.custody.read(ctx, self.path, bounds.IntentFileLimit(), true)
	if err != nil {
		return result, err
	}
	owner := result.custody.owners[0]
	if err := unix.Flock(int(owner.directory.file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return result, errors.Join(errors.New("V2 intent namespace is already owned"), err)
	}
	for _, name := range []string{releaseIntentV2Marker, releaseIntentV2Candidate} {
		_, err := owner.directory.stat(name)
		if !releaseMeasurementInputV2OnlyMissing(err) {
			return result, errors.Join(errors.New("V2 intent publication is unresolved; retained marker/preimage requires explicit recovery"), err)
		}
	}
	result.encoded = encoded
	if encoded == nil {
		self.v2.verified, self.v2.retainedFiles = nil, nil
		if self.v2.historyAdoption != nil {
			if _, err := self.v2.historyAdoption.request.matchPrefix(ctx, nil, false, bounds.IntentFileLimit()); err != nil {
				return result, err
			}
		}
		return result, result.custody.check()
	}
	if result.file, err = decodeSteeringIntentFileV2(ctx, encoded, bounds.IntentFileLimit()); err != nil {
		return result, err
	}
	// Sealed segments are owned and charged like every other retained file.
	logical, err := readSteeringIntentHistoryV2(ctx, result.file, bounds.IntentFileLimit(), func(name string, maximum uint64) ([]byte, error) {
		return result.custody.read(ctx, filepath.Join(self.stateDir, filepath.FromSlash(name)), maximum, false)
	})
	if err != nil {
		return result, err
	}
	all, history := logical.all, logical.history
	if self.v2.historyAdoption != nil {
		if _, err := self.v2.historyAdoption.request.matchPrefix(ctx, all, true, bounds.IntentFileLimit()); err != nil {
			return result, err
		}
	}
	// Entries before reusable passed complete verification earlier in this
	// process with these exact bytes, position, predecessors and authority.
	authority := self.v2.verifiedAuthority()
	digests, digestible := logical.digests, logical.digests != nil
	if !digestible {
		digests, digestible = releaseIntentV2EntryDigests(all)
	}
	result.all, result.digests = all, digests
	reusable, anchor := 0, -1
	startup := releaseStartupVerifiedFrom(ctx)
	if digestible {
		reusable = self.v2.verified.reusablePrefix(authority, digests)
		anchor = self.v2.verified.optionsAnchor(reusable)
		// A new store, as at startup or after a failed startup attempt, keeps
		// the prefix this process or an accepted predecessor completely
		// verified, under the same reuse rules. Its last entry rebuilds only
		// the measurement options the next entry's lineage replay needs.
		if self.v2.verified == nil {
			if prefix := startup.intentPrefix(digests); prefix > 0 {
				reusable, anchor = prefix, prefix-1
			}
		}
	}
	// When an origin's startup sign-in did not complete, its attempt objects
	// can't be read, so the retained history is admitted from its own bytes
	// and commitments, as the startup replay admitted its cuts (owner decision
	// 57, 2026-12-12: "Replay locally, continue"). No entry is replayed at the
	// origins, and none is remembered as completely verified.
	local := self.v2.localAdmission()
	if local && len(all) > 0 {
		reusable, anchor = len(all), len(all)-1
	}
	// A failed read keeps the prefix it completely verified before the entry
	// it could not, while every retained file it read is still unchanged.
	verifiedEntries := 0
	defer func() {
		if resultErr != nil && digestible && !local && verifiedEntries > 0 && result != nil && result.custody.check() == nil {
			startup.rememberIntents(digests[:verifiedEntries], false)
		}
	}()
	verifiedOptions := make(map[int]ReleaseMeasurementV2Options, min(len(all), releaseIntentV2VerifiedTail))
	// Replaces the retained file identities only once the whole read passes.
	retainedFiles := make(map[[32]byte]releaseIntentV2RetainedFiles, reusable)
	seen := make(map[string]bool, len(all))
	var previous *SteeringIntent
	for index, intent := range all {
		decisionCfg, err := productionConfigForIntent(&self.v2.runtime.cfg, intent)
		if err != nil {
			return result, err
		}
		if err := requireOwnerRecycleProductionFirstIntent(decisionCfg, previous, intent.SubnetEpoch); err != nil {
			return result, err
		}
		if err := validateSteeringIntentLifecycle(intent, index < history); err != nil {
			return result, err
		}
		if err := intent.VerifyVectorHash(); err != nil {
			return result, err
		}
		if seen[intent.VectorHash] {
			return result, errors.New("V2 intent history repeats a vector")
		}
		seen[intent.VectorHash] = true
		var artifact *ReleaseMeasurementArtifact
		var measurement []byte
		var options ReleaseMeasurementV2Options
		optionsKnown := true
		if index < reusable {
			// Only the first entry's artifact is consulted below, for its
			// absent predecessor; reused lineage needs just the bytes, and only
			// the last reused entry's, as the next entry's predecessor.
			var retained, hashed *releaseIntentV2RetainedFiles
			if files, found := self.v2.retainedFiles[digests[index]]; found {
				retained = &files
			}
			artifact, measurement, hashed, err = self.readVerifiedMeasurementV2(ctx, result.custody, intent, retained, index == 0 || index == anchor, index == reusable-1)
			if err == nil && hashed != nil {
				retainedFiles[digests[index]] = *hashed
			}
			if err == nil && index == anchor {
				options, err = self.v2.runtime.measurementOptionsForIntent(ctx, intent, artifact)
			} else {
				options, optionsKnown = self.v2.verified.optionsAt(index)
			}
		} else {
			artifact, _, measurement, options, err = self.readMeasurementV2(ctx, result.custody, intent)
		}
		if err != nil {
			return result, fmt.Errorf("V2 intent %d: %w", index, err)
		}
		if previous == nil {
			if artifact.PreviousArtifactHash != "" {
				return result, errors.New("V2 intent history omits a predecessor")
			}
		} else {
			if err := validateSteeringIntentSuccessorWithGapsV2(previous, intent, self.v2.allowsIntentGap(previous, intent)); err != nil {
				return result, err
			}
			if index >= reusable {
				previousReplay, err := self.v2.runtime.measurementReplayOptionsV2(ctx, result.lastOptions, "history-lineage-previous")
				if err != nil {
					return result, err
				}
				currentReplay, err := self.v2.runtime.measurementReplayOptionsV2(ctx, options, "history-lineage-current")
				if err != nil {
					return result, err
				}
				if err := self.verifyMeasurementLineageV2(ctx, result.lastBytes, previousReplay, artifact, currentReplay); err != nil {
					return result, err
				}
			}
		}
		if optionsKnown && index >= len(all)-releaseIntentV2VerifiedTail {
			verifiedOptions[index] = options
		}
		previous, result.lastBytes, result.lastOptions = intent, measurement, options
		verifiedEntries = index + 1
	}
	if err := errors.Join(result.custody.check(), ctx.Err()); err != nil {
		return result, err
	}
	if digestible && !local {
		self.v2.rememberVerifiedHistory(authority, digests, verifiedOptions)
		startup.rememberIntents(digests, true)
	}
	self.v2.retainedFiles = retainedFiles
	return result, nil
}

// The same reviewed native no-replace/exchange primitive used by bounded EMA
// retains the exact displaced predecessor. A durable marker remains on every
// uncertain phase; no rename can erase conflicting user state silently.
func (self *IntentStore) writeV2(ctx context.Context, read *releaseIntentV2Read) (resultErr error) {
	limit := self.v2.runtime.cfg.EvidenceV2.Bounds.IntentFileLimit()
	encoded, err := marshalAttemptSettlementV2JSON(ctx, read.file, limit, true, true)
	if err != nil {
		return err
	}
	if err := read.custody.check(); err != nil {
		return err
	}
	owner := read.custody.owners[0]
	directory := owner.directory
	markerFile, err := directory.openFile(releaseIntentV2Marker, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	started := true
	defer func() {
		if resultErr != nil && started {
			self.v2.fault = errors.Join(errors.New("V2 intent publication is uncertain; exact marker/preimage retained"), resultErr)
		}
	}()
	markerBytes := []byte(fmt.Sprintf("%x\n%x\n", sha256.Sum256(read.encoded), sha256.Sum256(encoded)))
	markerWritten, writeErr := markerFile.Write(markerBytes)
	if markerWritten != len(markerBytes) {
		writeErr = errors.Join(writeErr, errors.New("V2 intent marker write was short"))
	}
	if err := errors.Join(writeErr, markerFile.Sync(), markerFile.Close(), directory.file.Sync()); err != nil {
		return err
	}
	marker, err := directory.stat(releaseIntentV2Marker)
	if err != nil {
		return err
	}
	candidateFile, err := directory.openFile(releaseIntentV2Candidate, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	written, writeErr := candidateFile.Write(encoded)
	if written != len(encoded) {
		writeErr = errors.Join(writeErr, errors.New("V2 intent write was short"))
	}
	syncErr := candidateFile.Sync()
	candidate, candidateErr := statAttemptPrivateFile(candidateFile)
	if err := errors.Join(writeErr, syncErr, candidateErr, candidateFile.Close()); err != nil {
		return err
	}
	currentCandidate, err := directory.stat(releaseIntentV2Candidate)
	if err != nil || currentCandidate != candidate || !candidate.regular() || candidate.mode&0o777 != 0o600 || candidate.links != 1 || candidate.size != int64(len(encoded)) {
		return errors.Join(errors.New("V2 intent candidate descriptor/name or private shape differs"), err)
	}
	if err := errors.Join(read.custody.check(), ctx.Err()); err != nil {
		return err
	}
	if err := publishHeadEMAStoreV2File(directory.file, releaseIntentV2Candidate, owner.name, !owner.initialMissing); err != nil {
		return err
	}
	published, err := directory.stat(owner.name)
	if err != nil || !sameHeadEMAStoreV2RenamedFile(published, candidate) {
		return errors.Join(errors.New("V2 intent candidate changed at publication"), err)
	}
	publishedFile, err := directory.openFile(owner.name, unix.O_RDONLY, 0)
	if err != nil {
		return err
	}
	publishedDigest, publishedErr := hashHeadEMAStoreV2File(ctx, publishedFile, published, limit)
	if err := errors.Join(publishedErr, publishedFile.Close()); err != nil {
		return err
	}
	if publishedDigest != sha256.Sum256(encoded) {
		return errors.New("V2 intent published bytes differ from the owned candidate")
	}
	var displaced *attemptPrivateFileState
	if !owner.initialMissing {
		state, err := directory.stat(releaseIntentV2Candidate)
		if err != nil || owner.witness == nil || !sameHeadEMAStoreV2RenamedFile(state, *owner.witness) {
			return errors.Join(errors.New("V2 intent displaced predecessor differs; retained for recovery"), err)
		}
		file, err := directory.openFile(releaseIntentV2Candidate, unix.O_RDONLY, 0)
		if err != nil {
			return err
		}
		digest, hashErr := hashHeadEMAStoreV2File(ctx, file, state, limit)
		if err := errors.Join(hashErr, file.Close()); err != nil {
			return err
		}
		if digest != sha256.Sum256(read.encoded) {
			return errors.New("V2 intent displaced predecessor bytes differ")
		}
		displaced = &state
	}
	owner.witness, owner.initialMissing = &published, false
	if err := errors.Join(directory.file.Sync(), read.custody.check(), ctx.Err()); err != nil {
		return err
	}
	if displaced != nil {
		if err := unlinkHeadEMAStoreV2Owned(directory, releaseIntentV2Candidate, *displaced); err != nil {
			return err
		}
	}
	if err := unlinkHeadEMAStoreV2Owned(directory, releaseIntentV2Marker, marker); err != nil {
		return err
	}
	if err := errors.Join(directory.file.Sync(), read.custody.check(), ctx.Err()); err != nil {
		return err
	}
	started = false
	return nil
}

func (self *IntentStore) currentV2(ctx context.Context) (result *SteeringIntent, resultErr error) {
	release, err := self.acquireV2(ctx)
	if err != nil {
		return nil, err
	}
	sequence := self.v2.runtime.progress.nextSequence()
	defer func() { self.finishProgressV2(release, sequence, result, resultErr) }()
	read, err := self.readV2(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, read.custody.close(), ctx.Err())
		if resultErr != nil {
			result = nil
		}
	}()
	return read.file.Current, nil
}

func (self *IntentStore) authenticatedIntentsV2(ctx context.Context) (result []SteeringIntent, resultErr error) {
	release, err := self.acquireV2(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	read, err := self.readV2(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, read.custody.close(), ctx.Err())
		if resultErr != nil {
			result = nil
		}
	}()
	result = slices.Clone(read.file.History)
	if read.file.Current != nil {
		result = append(result, *read.file.Current)
	}
	return result, nil
}

func (self *IntentStore) measurementArtifactV2(ctx context.Context, intent *SteeringIntent) (artifact *ReleaseMeasurementArtifact, verified *VerifiedReleaseMeasurement, resultErr error) {
	release, err := self.acquireV2(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	custody := &releaseEvidenceV2StartupReferences{remaining: self.v2.runtime.cfg.EvidenceV2.Bounds.MaxHistoryBytes}
	defer func() {
		resultErr = errors.Join(resultErr, custody.close(), ctx.Err())
		if resultErr != nil {
			artifact, verified = nil, nil
		}
	}()
	if self.v2.localAdmission() {
		// the retained artifact, checked against its intent's commitments and
		// not replayed at the origins (owner decision 57); nothing is verified
		artifact, _, _, resultErr = self.readVerifiedMeasurementV2(ctx, custody, intent, nil, true, false)
		return
	}
	artifact, verified, _, _, resultErr = self.readMeasurementV2(ctx, custody, intent)
	return
}

// Whether this process admits its retained intents from their own bytes: an
// origin's startup sign-in did not complete, so its startup replay admitted
// every unit locally (releaseEvidenceV2StartupHistory.signInLocal).
func (self *releaseIntentV2Owner) localAdmission() bool {
	return self != nil && self.runtime != nil && self.runtime.history != nil && self.runtime.history.signInLocal
}

func (self *IntentStore) beginV2(ctx context.Context, intent SteeringIntent) (result *SteeringIntent, resultErr error) {
	release, err := self.acquireV2(ctx)
	if err != nil {
		return nil, err
	}
	sequence := self.v2.runtime.progress.nextSequence()
	defer func() { self.finishProgressV2(release, sequence, result, resultErr) }()
	read, err := self.readV2(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		resultErr = errors.Join(resultErr, read.custody.close(), ctx.Err())
		if resultErr != nil {
			result = nil
		}
	}()
	current := read.file.Current
	if err := requireOwnerRecycleProductionFirstIntent(&self.v2.runtime.cfg, current, intent.SubnetEpoch); err != nil {
		return nil, err
	}
	if err := self.v2.historyAdoption.requireFirstEpoch(current, intent.SubnetEpoch); err != nil {
		return nil, err
	}
	if err := self.v2.nativeGapBridge.requireFirstEpoch(current, intent.SubnetEpoch); err != nil {
		return nil, err
	}
	if current != nil && current.SubnetEpoch == intent.SubnetEpoch {
		if current.Status == "pending" {
			return nil, ErrSteeringIntentPending
		}
		if current.Status == "finalized" || current.Status == "applied" {
			return nil, ErrSteeringAlreadyFinal
		}
	}
	artifact, _, _, options, err := self.readMeasurementV2(ctx, read.custody, &intent)
	if err != nil {
		return nil, err
	}
	if current == nil {
		if artifact.PreviousArtifactHash != "" {
			return nil, errors.New("first V2 intent invents a predecessor")
		}
	} else {
		if err := validateSteeringIntentSuccessorWithGapsV2(current, &intent, self.v2.allowsIntentGap(current, &intent)); err != nil {
			return nil, err
		}
		previousReplay, err := self.v2.runtime.measurementReplayOptionsV2(ctx, read.lastOptions, "begin-lineage-previous")
		if err != nil {
			return nil, err
		}
		currentReplay, err := self.v2.runtime.measurementReplayOptionsV2(ctx, options, "begin-lineage-current")
		if err != nil {
			return nil, err
		}
		if err := self.verifyMeasurementLineageV2(ctx, read.lastBytes, previousReplay, artifact, currentReplay); err != nil {
			return nil, err
		}
		read.file.History = append(read.file.History, *current)
	}
	intent.Schema, intent.Status = steeringIntentSchema, "pending"
	intent.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	intent.UpdatedAt = intent.CreatedAt
	intent.VectorHash, err = intent.computeVectorHash()
	if err != nil {
		return nil, err
	}
	if err := validateSteeringIntentLifecycle(&intent, false); err != nil {
		return nil, err
	}
	read.file.Current = &intent
	// Only begin grows the history, so only begin seals it.
	if err := self.sealHistoryV2(ctx, read, self.v2.runtime.cfg.EvidenceV2.Bounds.IntentFileLimit()); err != nil {
		return nil, err
	}
	if err := self.writeV2(ctx, read); err != nil {
		return nil, err
	}
	return &intent, nil
}

// Generic lifecycle changes keep the normal changed-entry replay requirement.
func (self *IntentStore) updateV2(ctx context.Context, vectorHash, status string, mutate func(*SteeringIntent) error) error {
	return self.updateV2WithOwnedApplication(ctx, vectorHash, status, mutate, false)
}

// Only the canonical application owner may retain its completed changed-entry
// proof, after atomic publication and every actual custody close have passed.
func (self *IntentStore) updateV2WithOwnedApplication(ctx context.Context, vectorHash, status string, mutate func(*SteeringIntent) error, ownedApplication bool) (resultErr error) {
	release, err := self.acquireV2(ctx)
	if err != nil {
		return err
	}
	sequence := self.v2.runtime.progress.nextSequence()
	var current *SteeringIntent
	defer func() { self.finishProgressV2(release, sequence, current, resultErr) }()
	read, err := self.readV2(ctx)
	if err != nil {
		return err
	}
	var applicationMemo *releaseIntentV2OwnedApplicationMemo
	defer func() {
		resultErr = errors.Join(resultErr, read.custody.close(), ctx.Err())
		if resultErr == nil {
			self.v2.rememberOwnedApplication(applicationMemo, read)
		}
	}()
	if read.file.Current == nil || read.file.Current.VectorHash != vectorHash {
		return errors.New("V2 intent differs from the current immutable vector")
	}
	current = read.file.Current
	if ownedApplication && status == "applied" {
		applicationMemo = self.v2.captureOwnedApplication(read)
	}
	if mutate != nil {
		if err := mutate(read.file.Current); err != nil {
			return err
		}
	}
	read.file.Current.Status, read.file.Current.UpdatedAt = status, time.Now().UTC().Format(time.RFC3339Nano)
	if err := validateSteeringIntentLifecycle(read.file.Current, false); err != nil {
		return err
	}
	_, _, _, options, err := self.readMeasurementV2(ctx, read.custody, read.file.Current)
	if err != nil {
		return err
	}
	applicationMemo.complete(read, options)
	return self.writeV2(ctx, read)
}

// Construction follows semantic startup; no opaque callback supplies replay
// approval, and no legacy store is upgraded by examining a candidate schema.
func newReleaseIntentStoreV2(runtime *releaseRuntimeV2) (*IntentStore, error) {
	if runtime == nil || runtime.ctx == nil || runtime.history == nil {
		return nil, errors.New("V2 intent startup owner is absent")
	}
	if !filepath.IsAbs(runtime.cfg.StateDir) {
		return nil, errors.New("V2 intent state path is not absolute")
	}
	return &IntentStore{path: filepath.Join(runtime.cfg.StateDir, "steering-intents.json"), stateDir: runtime.cfg.StateDir, v2: &releaseIntentV2Owner{ctx: runtime.ctx, runtime: runtime,
		provisionalEpochGaps: runtime.history.retainedStartup && provisionalClosedNativeInputEnabled(&runtime.cfg), historyAdoption: runtime.history.historyAdoption,
		nativeGapBridge: runtime.history.nativeGapBridge}}, nil
}

// Replay and Begin admit the same gap edges; every other edge is consecutive.
func (self *releaseIntentV2Owner) allowsIntentGap(previous, current *SteeringIntent) bool {
	return self.provisionalEpochGaps || self.historyAdoption.allowsIntentEdge(previous, current) || self.nativeGapBridge.allowsIntentEdge(previous, current)
}

func (self *IntentStore) markFinalizedV2(ctx context.Context, vectorHash, extrinsicHash string, block uint64, blockHash string, revealBlock uint64, values []uint16) error {
	return self.updateV2(ctx, vectorHash, "finalized", func(intent *SteeringIntent) error {
		if intent.Status != "pending" || intent.Prepared == nil || extrinsicHash != intent.Prepared.ExtrinsicHash || block == 0 || blockHash == "" || revealBlock != intent.Prepared.RevealBlock || !slices.Equal(values, intent.Prepared.Values) {
			return errors.New("V2 finalized receipt differs from exact prepared bytes")
		}
		intent.ExtrinsicHash, intent.FinalizedBlock, intent.FinalizedBlockHash, intent.RevealBlock, intent.Values = extrinsicHash, block, blockHash, revealBlock, slices.Clone(values)
		intent.Error = ""
		return nil
	})
}

func (self *IntentStore) markFailedV2(ctx context.Context, vectorHash string, cause error) error {
	return self.updateV2(ctx, vectorHash, "failed", func(intent *SteeringIntent) error {
		if cause == nil || cause.Error() == "" || intent.Status != "pending" && intent.Status != "finalized" {
			return errors.New("V2 failure has no real unfinished intent/cause")
		}
		intent.Error = cause.Error()
		return nil
	})
}

func (self *IntentStore) markAppliedV2(ctx context.Context, vectorHash string, block uint64, blockHash string) error {
	return self.updateV2WithOwnedApplication(ctx, vectorHash, "applied", func(intent *SteeringIntent) error {
		if intent.Status != "finalized" || block < intent.RevealBlock || blockHash == "" {
			return errors.New("V2 application receipt precedes finalized reveal")
		}
		intent.ApplicationBlock, intent.ApplicationBlockHash = block, blockHash
		return nil
	}, true)
}
