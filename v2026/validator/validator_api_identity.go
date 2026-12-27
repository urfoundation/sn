package validator

// Every request this validator makes to an operator's api carries its SN25
// validator rate class token beside its client bearer while it holds one
// (owner decision 2026-11-24), so the operator's lb charges an admitted
// validator's requests to the validator rate class. Without a class token a
// request is sent as before, with no bearer added, so its limits are today's. The api mints the class token (POST /sn/validator-class) on a
// VPK class consent while the reserved upload admission admits the
// activation; it lives at most five minutes and is refreshed before it ends.
//
// An identity is installed per api origin once the operator runtime has its
// api session, and every api client's transport is wrapped by
// validatorAPITransport, which adds the headers only to requests for an
// installed origin's host. Requests to anything else (chain RPC, drand, the
// trail /verify requests through provider tunnels) are untouched.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urfoundation/sn/v2026/protocol"
)

const (
	// a class token is refreshed when less than this is left of it
	validatorClassRefreshMargin = 2 * time.Minute
	// after a failed mint the next waits this long, doubling up to the maximum
	validatorClassRetryInterval        = 30 * time.Second
	maximumValidatorClassRetryInterval = 4 * time.Minute
	validatorClassMintTimeout          = 10 * time.Second
	// a request with no live token waits at most this long for a mint
	validatorClassMintWait = 2 * time.Second
	// a class token lives at most this long, as the api mints it
	validatorClassMaximumLifetime   = 5*time.Minute + 30*time.Second
	maximumValidatorClassTokenBytes = 1024
	validatorClassMintPath          = "/sn/validator-class"
)

// One api origin's identity: the client bearer, and the rate class tokens when
// this validator has an activation. Without them nothing is added.
type validatorAPIIdentity struct {
	// the live api session's credential, or "" when it has none now
	credential func() string
	// nil without an activation
	class *validatorClassTokens
}

// The installed identities by lowercase api host. Copied on write. Two
// runtimes may name the same api origin; their requests can't be told apart
// by host, so such a host gets no identity until one of them is removed.
var validatorAPIIdentities atomic.Pointer[map[string][]*validatorAPIIdentity]
var validatorAPIIdentitiesLock sync.Mutex

// Installs identity for the api at origin until the returned func runs.
func installValidatorAPIIdentity(origin string, identity *validatorAPIIdentity) (func(), error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || identity == nil || identity.credential == nil {
		return nil, errors.New("validator api identity needs an api origin and a credential")
	}
	host := strings.ToLower(parsed.Host)
	updateValidatorAPIIdentities(func(identities map[string][]*validatorAPIIdentity) {
		identities[host] = append(identities[host], identity)
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			updateValidatorAPIIdentities(func(identities map[string][]*validatorAPIIdentity) {
				kept := []*validatorAPIIdentity{}
				for _, installed := range identities[host] {
					if installed != identity {
						kept = append(kept, installed)
					}
				}
				if len(kept) == 0 {
					delete(identities, host)
				} else {
					identities[host] = kept
				}
			})
			if identity.class != nil {
				identity.class.close()
			}
		})
	}, nil
}

// Replaces the installed identities with update's change to a copy.
func updateValidatorAPIIdentities(update func(map[string][]*validatorAPIIdentity)) {
	validatorAPIIdentitiesLock.Lock()
	defer validatorAPIIdentitiesLock.Unlock()
	next := map[string][]*validatorAPIIdentity{}
	if current := validatorAPIIdentities.Load(); current != nil {
		for host, installed := range *current {
			next[host] = append([]*validatorAPIIdentity{}, installed...)
		}
	}
	update(next)
	validatorAPIIdentities.Store(&next)
}

// The one installed identity of a request's host, or nil.
func validatorAPIIdentityOf(r *http.Request) *validatorAPIIdentity {
	identities := validatorAPIIdentities.Load()
	if identities == nil || r == nil || r.URL == nil {
		return nil
	}
	if installed := (*identities)[strings.ToLower(r.URL.Host)]; len(installed) == 1 {
		return installed[0]
	}
	return nil
}

// Adds an installed api origin's class token, with its bearer, to each
// request for it, leaving any Authorization or class header the request
// already has.
type validatorAPITransportWrapper struct {
	base http.RoundTripper
}

// Wraps base, or http.DefaultTransport when base is nil, for an api client.
func validatorAPITransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &validatorAPITransportWrapper{base: base}
}

// The transport a wrapper sends with, for tests.
func validatorAPITransportBase(transport http.RoundTripper) http.RoundTripper {
	if wrapper, ok := transport.(*validatorAPITransportWrapper); ok {
		return wrapper.base
	}
	return transport
}

// Whether two client transports send the same way: equal, or each the
// identity wrapper over the same transport.
func sameValidatorAPITransport(a http.RoundTripper, b http.RoundTripper) bool {
	wrapperA, okA := a.(*validatorAPITransportWrapper)
	wrapperB, okB := b.(*validatorAPITransportWrapper)
	if okA != okB {
		return false
	}
	if okA {
		return wrapperA.base == wrapperB.base
	}
	return a == b
}

// Closes base's idle connections, as http.Client.CloseIdleConnections does
// for an unwrapped transport.
func (self *validatorAPITransportWrapper) CloseIdleConnections() {
	if closer, ok := self.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// See http.RoundTripper. A request for an installed api gets the validator's
// bearer and class token together, or neither: without a class token it is
// sent as it is, so its limits stay those of a request without either
// (owner decision 2026-11-24). A request that carries its own bearer keeps it,
// and the class token names that bearer's client. The request is cloned
// before its headers change.
//
// A request whose context requires the validator's credentials
// (withValidatorAPICredentialRequired) is never sent without them to an api
// whose activation this validator holds: without a class token or a bearer
// it fails with errValidatorAPICredentialMissing, which a caller retries. An
// api with no installed identity, one this validator holds no activation at,
// or one whose newest class mint answered 404 (it has no validator class, so
// its reads are open) still gets the request as it is.
func (self *validatorAPITransportWrapper) RoundTrip(r *http.Request) (*http.Response, error) {
	identity := validatorAPIIdentityOf(r)
	if identity == nil || identity.class == nil || r.URL.Path == validatorClassMintPath || r.Header.Get(protocol.ValidatorClassHeader) != "" {
		return self.base.RoundTrip(r)
	}
	required := validatorAPICredentialRequired(r.Context())
	token := identity.class.current(r.Context())
	if token == "" {
		if required && !identity.class.absent() {
			return nil, errValidatorAPICredentialMissing
		}
		return self.base.RoundTrip(r)
	}
	bearer := ""
	if r.Header.Get("Authorization") == "" {
		credential := identity.credential()
		if credential == "" {
			if required {
				return nil, errValidatorAPICredentialMissing
			}
			return self.base.RoundTrip(r)
		}
		bearer = "Bearer " + credential
	}
	clone := r.Clone(r.Context())
	if bearer != "" {
		clone.Header.Set("Authorization", bearer)
	}
	clone.Header.Set(protocol.ValidatorClassHeader, token)
	return self.base.RoundTrip(clone)
}

// A request with this in its context must carry the validator's bearer and
// class token to an api whose activation the validator holds (owner decision
// 51, 2026-12-12: the api answers the attempt objects only to its monitor and
// admitted validators once its reads close).
type validatorAPICredentialRequiredKey struct{}

// The transport had no class token or bearer for a request that requires
// them. A mint is retried in the background, so a later request may carry
// them: a read classifies this as retryable (classifyReleaseRetryBounded).
var errValidatorAPICredentialMissing = errors.New("validator api credential is not available yet for a request that requires it")

// ctx, for a request the api answers only with this validator's credentials.
func withValidatorAPICredentialRequired(ctx context.Context) context.Context {
	return context.WithValue(ctx, validatorAPICredentialRequiredKey{}, true)
}

// Whether ctx's request must carry the validator's credentials.
func validatorAPICredentialRequired(ctx context.Context) bool {
	required, _ := ctx.Value(validatorAPICredentialRequiredKey{}).(bool)
	return required
}

// One api origin's class tokens. A token is used until the refresh margin,
// then minted again in the background while requests keep using it; only a
// request with no live token waits for a mint, and at most
// validatorClassMintWait. A failed mint is retried after 30 s, doubling to
// 4 min while it keeps failing. Until a mint succeeds, requests are sent as
// they are.
type validatorClassTokens struct {
	// the operator runtime's: its end ends a running mint
	ctx    context.Context
	cancel context.CancelFunc
	noID   uint64

	endpoint   string
	credential func() string
	signer     *validatorAttemptUploadSigner
	// unwrapped, so a mint never asks for a class token itself
	client   *http.Client
	now      func() time.Time
	mintWait time.Duration

	lock        sync.Mutex
	token       string
	expires     time.Time
	nextAttempt time.Time
	retry       time.Duration
	// closed when the running mint ends; nil when none runs
	minting chan struct{}
	// the last mint's outcome, so diagnostics report only changes
	ready  bool
	failed bool
	closed bool
	// the newest mint's answer: its HTTP status (0 when none came), the
	// cause of its failure, and its error
	status int
	cause  releaseDiagnosticCause
	err    error
}

func newValidatorClassTokens(ctx context.Context, noID uint64, origin string, credential func() string, signer *validatorAttemptUploadSigner) (*validatorClassTokens, error) {
	base, err := url.Parse(origin)
	if err != nil || base.Host == "" || credential == nil || signer == nil {
		return nil, errors.New("validator class tokens need an api origin, a credential and a signer")
	}
	ctx, cancel := context.WithCancel(ctx)
	return &validatorClassTokens{
		ctx:        ctx,
		cancel:     cancel,
		noID:       noID,
		endpoint:   base.ResolveReference(&url.URL{Path: validatorClassMintPath}).String(),
		credential: credential,
		signer:     signer,
		client: &http.Client{Timeout: validatorClassMintTimeout, Transport: releaseAPIHTTPTransport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		now:      time.Now,
		mintWait: validatorClassMintWait,
	}, nil
}

// The token to send now, or "" when there is none.
func (self *validatorClassTokens) current(ctx context.Context) string {
	now := self.now()
	self.lock.Lock()
	live := self.liveWithLock(now)
	if live != "" && now.Add(validatorClassRefreshMargin).Before(self.expires) {
		self.lock.Unlock()
		return live
	}
	minting := self.minting
	// without a session there is nothing to consent for, so no attempt is spent
	if minting == nil && !self.closed && !now.Before(self.nextAttempt) && self.credential() != "" {
		minting = make(chan struct{})
		self.minting = minting
		go self.refresh(minting)
	}
	self.lock.Unlock()
	if live != "" || minting == nil {
		return live
	}
	wait := time.NewTimer(self.mintWait)
	defer wait.Stop()
	select {
	case <-minting:
	case <-wait.C:
	case <-ctx.Done():
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.liveWithLock(self.now())
}

// The held token if it has not expired.
func (self *validatorClassTokens) liveWithLock(now time.Time) string {
	if self.token != "" && now.Before(self.expires) {
		return self.token
	}
	return ""
}

// One background mint; minting closes when it has been recorded.
func (self *validatorClassTokens) refresh(minting chan struct{}) {
	defer close(minting)
	now := self.now()
	token, expires, status, cause, err := self.mint(now)
	self.lock.Lock()
	self.minting = nil
	self.status, self.cause, self.err = status, cause, err
	code := ""
	if err != nil {
		self.retry = min(max(2*self.retry, validatorClassRetryInterval), maximumValidatorClassRetryInterval)
		self.nextAttempt = now.Add(self.retry)
		if !self.failed && self.ctx.Err() == nil {
			code = "validator_class_unavailable"
		}
		self.ready, self.failed = false, true
	} else {
		self.token, self.expires, self.nextAttempt, self.retry = token, expires, time.Time{}, 0
		if !self.ready {
			code = "validator_class_ready"
		}
		self.ready, self.failed = true, false
	}
	self.lock.Unlock()
	if code != "" {
		releaseDiagnostic(self.ctx, "operator", code, 0, false, 0, releaseDiagnosticFacts{operatorId: self.noID, operatorKnown: true, cause: cause})
	}
}

// Ends a running mint and waits for it; no mint starts after.
func (self *validatorClassTokens) close() {
	self.lock.Lock()
	self.closed = true
	minting := self.minting
	self.lock.Unlock()
	self.cancel()
	if minting != nil {
		<-minting
	}
}

// One mint: the class consent for the current credential, beside it. The
// status is the answer's HTTP status, 0 when none came; the cause classifies
// a failure for the diagnostics and for a sign-in (await).
func (self *validatorClassTokens) mint(now time.Time) (string, time.Time, int, releaseDiagnosticCause, error) {
	credential := self.credential()
	if credential == "" {
		return "", time.Time{}, 0, releaseDiagnosticUnavailable, errors.New("validator class mint has no api session")
	}
	header, err := self.signer.classHeaderAt(credential, now)
	if err != nil {
		return "", time.Time{}, 0, releaseDiagnosticHardError, err
	}
	ctx, cancel := context.WithTimeout(self.ctx, validatorClassMintTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, self.endpoint, nil)
	if err != nil {
		return "", time.Time{}, 0, releaseDiagnosticHardError, err
	}
	request.Header.Set("Authorization", "Bearer "+credential)
	request.Header.Set(protocol.ValidatorClassIntentHeader, header)
	response, err := self.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", time.Time{}, 0, releaseDiagnosticTimeout, err
		}
		return "", time.Time{}, 0, releaseDiagnosticTransport, err
	}
	defer response.Body.Close()
	status := response.StatusCode
	body, err := io.ReadAll(io.LimitReader(response.Body, 16*1024))
	if err != nil {
		return "", time.Time{}, status, releaseDiagnosticTransport, err
	}
	switch {
	case status == http.StatusOK:
	case 500 <= status:
		return "", time.Time{}, status, releaseDiagnosticUnavailable, errors.New("validator class mint answered " + response.Status)
	default:
		// refused: the admission does not admit this validator, or the
		// consent; a 404 is an api without the validator class (absent)
		return "", time.Time{}, status, releaseDiagnosticHardError, errors.New("validator class mint answered " + response.Status)
	}
	var result struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", time.Time{}, status, releaseDiagnosticHardError, err
	}
	if result.Token == "" || maximumValidatorClassTokenBytes < len(result.Token) || !now.Before(result.ExpiresAt) || now.Add(validatorClassMaximumLifetime).Before(result.ExpiresAt) {
		return "", time.Time{}, status, releaseDiagnosticHardError, errors.New("validator class mint answered no usable token")
	}
	return result.Token, result.ExpiresAt, status, releaseDiagnosticUnknown, nil
}

// Whether the newest mint answered 404: this api has no validator class, so
// its attempt reads are still open, and a request that requires the
// validator's credentials is sent as it is. Operator servers have served the
// mint since 2026-11-24; a later mint can still find the class.
func (self *validatorClassTokens) absent() bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.status == http.StatusNotFound
}

// What a sign-in learns from a mint (await).
type validatorClassOutcome int

const (
	// a live class token is held
	validatorClassHeld validatorClassOutcome = iota
	// the mint answered 404: the api has no validator class, and its reads
	// are open
	validatorClassAbsent
	// the mint was refused, or answered no usable token: the operator must
	// act
	validatorClassRefused
	// the mint failed for now: 5xx, a timeout, the transport, or no session
	validatorClassUnavailable
)

// The outcome of a mint, for a sign-in that must know it before its reads
// start. Without a live token a mint runs now, whatever the backoff, and is
// waited for; one already running is joined. The error is the mint's.
func (self *validatorClassTokens) await(ctx context.Context) (validatorClassOutcome, error) {
	self.lock.Lock()
	if self.liveWithLock(self.now()) != "" {
		self.lock.Unlock()
		return validatorClassHeld, nil
	}
	if self.closed {
		self.lock.Unlock()
		return validatorClassUnavailable, errors.New("validator class tokens are closed")
	}
	minting := self.minting
	if minting == nil {
		minting = make(chan struct{})
		self.minting = minting
		go self.refresh(minting)
	}
	self.lock.Unlock()
	select {
	case <-minting:
	case <-ctx.Done():
		return validatorClassUnavailable, ctx.Err()
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	switch {
	case self.liveWithLock(self.now()) != "":
		return validatorClassHeld, nil
	case self.status == http.StatusNotFound:
		return validatorClassAbsent, self.err
	case self.cause == releaseDiagnosticHardError:
		return validatorClassRefused, self.err
	default:
		return validatorClassUnavailable, self.err
	}
}
