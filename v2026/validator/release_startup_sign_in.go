//go:build linux || darwin

// The startup replay reads the attempt objects at the replica origins. Once an
// operator closes those reads (owner decision 51, 2026-12-12), only its
// monitor and admitted validators may read them, so the startup signs in each
// origin's operator before it replays (owner decision 55, 2026-12-12: the
// startup replay signs in before the disk-and-intent-history stage). The
// session then passes to that operator's runtime, whose first sign-in it is
// (docs/ATTEMPT-READS-SIGN-IN.md §1).
package validator

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/urfoundation/sn/v2026/clientauth"
	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The operator api session, with the runtime's budgets.
func newReleaseOperatorAPI(ctx context.Context, op OperatorConfig) (*connect.ClientStrategy, *sdk.Api) {
	strategySettings := connect.DefaultClientStrategySettings()
	// Processed ClientKey replies wait for a shared chain observation. Match
	// provider registration budgets while retaining each trail's own context.
	strategySettings.RequestTimeout = 120 * time.Second
	strategySettings.ConnectTimeout = 45 * time.Second
	if apiURL, err := url.Parse(op.APIURL); err == nil && apiURL.Scheme == "http" {
		if address := net.ParseIP(apiURL.Hostname()); address != nil && address.IsLoopback() {
			// Local control requests need one budget, without resilient route splits.
			strategySettings.EnableResilient = false
		}
	}
	strategy := connect.NewClientStrategy(ctx, strategySettings)
	return strategy, sdk.NewApi(ctx, strategy, op.APIURL)
}

// The result an operator's runtime takes as its first sign-in.
type releaseStartupSignInResult struct {
	token    string
	clientID connect.Id
	// a production sign-in that did not complete, unavailable or needing the
	// operator: the runtime handles it as its own first attempt, so it polls
	// or latches as before
	failure error
	// removes the startup identity, once the runtime's own takes over or its
	// session is lost
	removeIdentity func()
}

// One origin operator's startup sign-in. The startup owns its session until
// the operator's runtime takes it.
type releaseStartupSignIn struct {
	noID     uint64
	strategy *connect.ClientStrategy
	api      *sdk.Api
	result   releaseStartupSignInResult
	// the installed startup identity; nil once removed. The runtime removes
	// it from its own goroutine (owner.run), so the lock guards it.
	lock      sync.Mutex
	identity  *validatorAPIIdentity
	uninstall func()
	// no class token: the mint was refused or failed (production)
	classFailed bool
	taken       bool
}

// Whether this operator's origin can't be read with its credentials, so the
// replay admits local bytes.
func (self *releaseStartupSignIn) local() bool {
	return self.result.failure != nil || self.classFailed
}

// Removes the startup identity; the session stays for the runtime.
func (self *releaseStartupSignIn) removeIdentity() {
	if self == nil {
		return
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.uninstall != nil {
		self.uninstall()
		self.uninstall, self.identity = nil, nil
	}
}

// The session and result, once, for the operator's runtime; nil when there
// is none for noID. The startup identity stays installed, since startup reads
// follow the runtimes' creation, until the runtime's own identity takes over
// (releaseStartupSignInResult.removeIdentity).
func (self *releaseStartupSignIn) take(noID uint64) (*connect.ClientStrategy, *sdk.Api, *releaseStartupSignInResult) {
	if self == nil || self.taken || self.noID != noID {
		return nil, nil, nil
	}
	self.taken = true
	result := self.result
	result.removeIdentity = self.removeIdentity
	return self.strategy, self.api, &result
}

// Closes what no runtime took.
func (self *releaseStartupSignIn) close() error {
	if self == nil {
		return nil
	}
	self.removeIdentity()
	if self.taken {
		return nil
	}
	self.taken = true
	err := self.api.CloseAndWait(context.Background())
	self.strategy.Close()
	return releaseStageError("startup sign-in API", err)
}

// Signs in every operator whose api is a replica origin, at once, as their
// runtimes would. Sessions belong to service; the requests use attempt. In
// production a sign-in that doesn't complete doesn't hold the startup: today
// an api outage or a latched operator never stops a validator observing its
// native liabilities. Its replay then admits local bytes instead (local names
// the first such operator), and the runtime takes the result as its first
// sign-in. Elsewhere it fails the startup, as the runtime's sign-in does.
func signInReleaseStartupOrigins(service, attempt context.Context, cfg *ReleaseConfig, origins []string, inputs []releaseEvidenceV2ActivationInput, signIns map[uint64]*releaseStartupSignIn) (local bool, noID uint64, err error) {
	if service == nil || attempt == nil || cfg == nil || signIns == nil || len(origins) > len(cfg.Operators) {
		return false, 0, errors.New("startup sign-in census is incomplete")
	}
	type outcome struct {
		signIn *releaseStartupSignIn
		err    error
	}
	outcomes := make([]outcome, len(origins))
	sources := make([]*releaseAttemptUploadSourceV2, len(origins))
	for index, origin := range origins {
		op := cfg.Operators[index]
		if op.APIURL != origin {
			return false, 0, errors.New("startup sign-in origin differs from its configured operator")
		}
		if signIns[op.NoID] != nil {
			// signed in by an earlier attempt of this stage
			continue
		}
		for i := range inputs {
			if inputs[i].Config.NoID == op.NoID {
				if sources[index], err = newReleaseAttemptUploadSourceV2(cfg, inputs[i]); err != nil {
					return false, 0, err
				}
				break
			}
		}
		if sources[index] == nil {
			return false, 0, fmt.Errorf("no_id %d startup sign-in has no activation", op.NoID)
		}
	}
	var wait sync.WaitGroup
	for index := range origins {
		if sources[index] == nil {
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			op := cfg.Operators[index]
			signIn, err := signInReleaseStartupOperator(service, attempt, cfg, op, sources[index])
			if err == nil {
				if err = signIn.awaitClass(attempt, cfg, op); err != nil {
					err = errors.Join(err, signIn.close())
				}
			}
			outcomes[index] = outcome{signIn: signIn, err: err}
		}()
	}
	wait.Wait()
	var failures []error
	for index, result := range outcomes {
		if result.err != nil {
			failures = append(failures, result.err)
		} else if result.signIn != nil {
			signIns[cfg.Operators[index].NoID] = result.signIn
		}
	}
	for index := range origins {
		if signIn := signIns[cfg.Operators[index].NoID]; signIn != nil && signIn.local() && !local {
			local, noID = true, signIn.noID
		}
	}
	return local, noID, errors.Join(failures...)
}

// Opens an origin operator's session and signs it in with the operator's own
// files, as its runtime would, then installs its api identity. In production
// a sign-in that waits or needs the operator is kept as the runtime's first
// result; other failures are hard. Elsewhere every failure fails the
// startup, as the runtime's own sign-in does.
func signInReleaseStartupOperator(service, attempt context.Context, cfg *ReleaseConfig, op OperatorConfig, source *releaseAttemptUploadSourceV2) (_ *releaseStartupSignIn, returnErr error) {
	seed, err := loadClientSeed(op.ClientKeySeedFile)
	if err != nil {
		return nil, fmt.Errorf("no_id %d client key: %w", op.NoID, err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	strategy, api := newReleaseOperatorAPI(service, op)
	signIn := &releaseStartupSignIn{noID: op.NoID, strategy: strategy, api: api}
	defer func() {
		if returnErr != nil {
			returnErr = errors.Join(returnErr, signIn.close())
		}
	}()
	if isOwnerRecycleProductionConfig(cfg) {
		endpoint, err := api.NetworkClientRegistrationEndpoint()
		if err != nil {
			return nil, err
		}
		scope := clientauth.RegistrationScope{Endpoint: endpoint, DeploymentId: cfg.DeploymentID, ChainId: cfg.ChainID, GenesisHash: strings.ToLower(cfg.GenesisHash), Netuid: cfg.Netuid, ValidatorId: cfg.ValidatorID, OperatorNoId: op.NoID, ClientKey: "0x" + hex.EncodeToString(key.Public().(ed25519.PublicKey))}
		operation, cancel := productionAuthenticationAttemptContext(attempt)
		token, clientID, err := clientauth.LoadOrRegisterClientJwt(operation, api, op.NetworkJWTFile, op.ClientJWTFile, fmt.Sprintf("validator-%d no-%d", cfg.ValidatorID, op.NoID), scope, op.AllowClientRegistration)
		cancel()
		if err != nil {
			if contextErr := attempt.Err(); contextErr != nil {
				return nil, errors.Join(err, contextErr)
			}
			// the runtime's own classification (newProductionReleaseOperator)
			if wait, _ := productionRegistrationWait(err); wait || productionRegistrationLocalFailure(err) {
				signIn.result.failure = err
				return signIn, nil
			}
			return nil, err
		}
		signIn.result.token, signIn.result.clientID = token, clientID
	} else {
		token, clientID, err := clientauth.LoadOrCreateClientJwt(attempt, api, op.NetworkJWTFile, op.ClientJWTFile, fmt.Sprintf("validator-%d no-%d release-1.0", cfg.ValidatorID, op.NoID))
		if err != nil {
			if clientauth.IsNetworkCredentialRejected(err) {
				err = fmt.Errorf("%w; sign in again and write a fresh network JWT to %s", err, op.NetworkJWTFile)
			}
			return nil, fmt.Errorf("no_id %d authentication: %w", op.NoID, err)
		}
		signIn.result.token, signIn.result.clientID = token, clientID
	}
	identity, err := newReleaseValidatorAPIIdentity(service, op, api.GetByJwt, source)
	if err != nil {
		return nil, err
	}
	uninstall, err := installValidatorAPIIdentity(op.APIURL, identity)
	if err != nil {
		if identity.class != nil {
			identity.class.close()
		}
		return nil, err
	}
	signIn.identity, signIn.uninstall = identity, uninstall
	return signIn, nil
}

// Waits for the identity's first class mint, once it signed in. A held token,
// or an api without the class (its reads are open), lets the replay read the
// origin. In production a refused or failed mint leaves the replay local and
// the runtime's identity minting; elsewhere it fails the startup.
func (self *releaseStartupSignIn) awaitClass(attempt context.Context, cfg *ReleaseConfig, op OperatorConfig) error {
	if self.result.failure != nil || self.identity == nil || self.identity.class == nil {
		return nil
	}
	outcome, err := self.identity.class.await(attempt)
	if outcome == validatorClassHeld || outcome == validatorClassAbsent {
		return nil
	}
	if contextErr := attempt.Err(); contextErr != nil {
		return errors.Join(err, contextErr)
	}
	if !isOwnerRecycleProductionConfig(cfg) {
		return fmt.Errorf("no_id %d validator class: %w", op.NoID, err)
	}
	self.classFailed = true
	return nil
}

// Carries, into the startup history, that an origin's sign-in needs the
// operator, so the replay admits every retained unit from local bytes.
type releaseStartupLocalReplayKey struct{}

func withReleaseStartupLocalReplay(ctx context.Context, local bool) context.Context {
	if !local {
		return ctx
	}
	return context.WithValue(ctx, releaseStartupLocalReplayKey{}, true)
}

func releaseStartupLocalReplay(ctx context.Context) bool {
	local, _ := ctx.Value(releaseStartupLocalReplayKey{}).(bool)
	return local
}
