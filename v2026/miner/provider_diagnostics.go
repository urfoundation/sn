// Miner daemon diagnostics borrow one bounded exporter. Callback output never
// waits on stdout and never retains credentials, identities or raw errors.
package miner

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/urfoundation/sn/v2026/diagnostics"
)

const providerDiagnosticSchema = "urnetwork-provider-diagnostics-v1"

// Fixed events select their own domain; provider indices are numeric facts,
// never dynamic queue names or labels. These facts grant no serving authority.
type providerDiagnosticEvent uint8

const (
	providerAuthenticationWait providerDiagnosticEvent = iota
	providerJwtSaveFailed
	providerRejectionSaveFailed
	providerAuthenticationRejected
	providerClientKeySaveFailed
	providerTlsKeySaveFailed
	providerExtenderKeySaveFailed
	providerExtenderIdentityInvalid
	providerIdentityReady
	providerExtenderObserved
	providerStarted
	providerWorkerFailed
	providerStatusStarted
	providerStatusFailed
	providerStatusNotice
	providerStartupRecoveryRequired
	providerWorkCaptureRequired
	providerContractCaptureRequired
	providerNetworkSignInRejected
	providerNetworkTokenRenewed
	providerNetworkTokenRenewalWait
	providerNetworkTokenRenewalStopped
	providerNetworkSignInQuarantined
	// the state directory, and so the device's identity, is lost with its
	// container or the machine's memory (state_persistence.go)
	providerStateNotPersistent
	// a newer release is out and nothing here installs it (release_check.go)
	providerUpdateAvailable
	// no DNS over HTTPS server clients use answers from here (exit_dns.go)
	providerExitDnsBlocked
	// a proxy slot's udp goes through its proxy (proxy_slot_udp.go)
	providerProxyUdpEnabled
	// a proxy slot carries tcp only: its proxy carries no udp now
	providerProxyUdpTcpOnly
	// every slot's client was signed out (signed_out_provider.go)
	providerSignedOut
)

// The guidance of a rejected or no longer renewable network sign-in. The
// operator form is the one a provide --all-operators child needs.
const providerNetworkSignInGuidance = "Run `provider auth` to sign in again (for an operator of provide --all-operators: `provider auth --operator=<domain>`)."

// Immutable scalar status can be compared without formatting SDK error strings.
type providerExtenderObservation struct {
	Known            bool `json:"known"`
	Enabled          bool `json:"enabled"`
	Listening        bool `json:"listening"`
	ListenFailed     bool `json:"listen_failed"`
	ActivatedV4      bool `json:"activated_v4"`
	ActivatedV6      bool `json:"activated_v6"`
	ActivationFailed bool `json:"activation_failed"`
	Revoked          bool `json:"revoked"`
	// Why the extender is off or unpublished, one of the closed reasons of
	// extender_standing.go (tcp_443_permission_denied, tcp_443_in_use,
	// tcp_443_bind_failed, unreachable_on_tcp_443); the record's guidance
	// says the fix. Empty while nothing is wrong.
	Reason string `json:"reason,omitempty"`
	// the router port mapping's state, the sdk's fixed set (off, not_needed,
	// mapping, mapped, failed), never its reason (connect/EXTENDER.md S10)
	PortMapping string `json:"port_mapping,omitempty"`
}

// Optional operational delivery evidence is independent of status=ok, which
// retains its existing process-liveness meaning. Counters describe one run.
type providerDiagnosticStatus struct {
	Schema         string               `json:"schema"`
	Authentication diagnostics.Snapshot `json:"authentication"`
	Keys           diagnostics.Snapshot `json:"keys"`
	Extender       diagnostics.Snapshot `json:"extender"`
	Runtime        diagnostics.Snapshot `json:"runtime"`
}

// Tests observe actual construction and joined closure, without replacing the
// authentication, file or lifecycle operations that own these events.
type providerDiagnosticHooks struct {
	afterCreate func(*providerDiagnostics)
	afterClose  func(*providerDiagnostics, error)
}

// A private key avoids collisions with protocol and authentication contexts.
type providerDiagnosticHooksKey struct{}

// Concurrent producers share only this explicit instance's four fixed queues.
type providerDiagnostics struct{ exporter *diagnostics.Exporter }

// Refused sinks remain visible through snapshots; no synchronous fallback is
// attempted. The owning run must close this object on every subsequent exit.
func newProviderDiagnostics(ctx context.Context, writer io.Writer) (*providerDiagnostics, error) {
	exporter, err := diagnostics.New(ctx, writer, []string{"authentication", "keys", "extender", "runtime"})
	if err != nil {
		return nil, err
	}
	return &providerDiagnostics{exporter: exporter}, nil
}

// The original sink remains caller-owned; exporter descriptors and worker join.
func (self *providerDiagnostics) close() error {
	if self == nil {
		return nil
	}
	return self.exporter.Close()
}

// Missing publication is omitted, never synthesized as successful delivery.
func (self *providerDiagnostics) snapshot() *providerDiagnosticStatus {
	if self == nil {
		return nil
	}
	return &providerDiagnosticStatus{Schema: providerDiagnosticSchema, Authentication: self.exporter.Snapshot("authentication"), Keys: self.exporter.Snapshot("keys"), Extender: self.exporter.Snapshot("extender"), Runtime: self.exporter.Snapshot("runtime")}
}

// Preserve the existing wire vocabulary without invoking foreign methods.
// Opaque joins/custom wrappers remain unknown; original custody keeps the error.
func providerDiagnosticCause(err error) string {
	switch diagnostics.ClassifyCause(err) {
	case diagnostics.CauseNone:
		return "none"
	case diagnostics.CauseCanceled:
		return "canceled"
	case diagnostics.CauseTimeout:
		return "timeout"
	case diagnostics.CausePermission:
		return "permission"
	case diagnostics.CauseUnavailable:
		return "unavailable"
	}
	return "unknown" // No new miner wire cause is introduced for transport.
}

// Serialization has fixed field/count bounds before queue admission. An accepted
// offer means queued; only exporter snapshots report completed sink writes.
func (self *providerDiagnostics) observe(event providerDiagnosticEvent, provider uint64, known bool, err error, retry time.Duration, extender *providerExtenderObservation) {
	self.observeFile(event, provider, known, err, retry, extender, "")
}

// observeFile records an event that names a local file, such as the file a
// rejected network sign-in was set aside as. A path is no credential.
func (self *providerDiagnostics) observeFile(event providerDiagnosticEvent, provider uint64, known bool, err error, retry time.Duration, extender *providerExtenderObservation, file string) {
	self.observeGuided(event, provider, known, err, retry, extender, file, "")
}

// observeGuided records an event with one more guidance sentence, such as
// the fix for an extender that can't bind tcp 443, after the event's own.
func (self *providerDiagnostics) observeGuided(event providerDiagnosticEvent, provider uint64, known bool, err error, retry time.Duration, extender *providerExtenderObservation, file string, extraGuidance string) {
	if self == nil {
		return
	}
	domain, code := "runtime", "unknown"
	switch event {
	case providerAuthenticationWait:
		domain, code = "authentication", "retry_wait"
	case providerJwtSaveFailed:
		domain, code = "authentication", "jwt_save_failed"
	case providerRejectionSaveFailed:
		domain, code = "authentication", "rejection_save_failed"
	case providerAuthenticationRejected:
		domain, code = "authentication", "rejected"
	case providerClientKeySaveFailed:
		domain, code = "keys", "client_key_save_failed"
	case providerTlsKeySaveFailed:
		domain, code = "keys", "tls_key_save_failed"
	case providerExtenderKeySaveFailed:
		domain, code = "keys", "extender_key_save_failed"
	case providerExtenderIdentityInvalid:
		domain, code = "keys", "extender_identity_invalid"
	case providerIdentityReady:
		domain, code = "keys", "identity_available"
	case providerExtenderObserved:
		domain, code = "extender", "observed"
	case providerStarted:
		code = "provider_started"
	case providerWorkerFailed:
		code = "provider_worker_failed"
	case providerStatusStarted:
		code = "status_started"
	case providerStatusFailed:
		code = "status_failed"
	case providerStatusNotice:
		code = "http_notice"
	case providerStartupRecoveryRequired:
		domain, code = "authentication", "startup_recovery_required"
	case providerWorkCaptureRequired:
		code = "whole_work_capture_required"
	case providerContractCaptureRequired:
		code = "original_contract_capture_required"
	case providerNetworkSignInRejected:
		domain, code = "authentication", "network_sign_in_rejected"
	case providerNetworkTokenRenewed:
		domain, code = "authentication", "network_sign_in_renewed"
	case providerNetworkTokenRenewalWait:
		domain, code = "authentication", "network_sign_in_renewal_retry"
	case providerNetworkTokenRenewalStopped:
		domain, code = "authentication", "network_sign_in_renewal_stopped"
	case providerNetworkSignInQuarantined:
		domain, code = "authentication", "network_sign_in_quarantined"
	case providerStateNotPersistent:
		domain, code = "keys", minerFindingStateNotPersistent
	case providerUpdateAvailable:
		code = minerFindingUpdateAvailable
	case providerExitDnsBlocked:
		code = minerFindingExitDnsBlocked
	case providerProxyUdpEnabled:
		code = "proxy_udp_enabled"
	case providerProxyUdpTcpOnly:
		code = "proxy_udp_tcp_only"
	case providerSignedOut:
		domain, code = "authentication", "signed_out"
	}
	if event != providerExtenderObserved {
		extender = nil
	}
	if retry < 0 {
		retry = 0
	}
	guidance := ""
	if event == providerStartupRecoveryRequired {
		guidance = "Check proxy slots and restore original provider custody. Known new work: --allow-client-registration. Verified original legacy key/JWT: --adopt-legacy-provider-key. See miner/PROVIDER-REGISTRATION.md."
	}
	if event == providerSignedOut {
		guidance = signedOutProviderStartText + " (For an operator of provide --all-operators: `provider auth --operator=<domain>`.)"
	}
	if event == providerWorkCaptureRequired {
		guidance = "Restore the reviewed whole-work profile, original provider identity and private outbox. Supply --whole-work-capture and --whole-work-capture-sha256. See miner/PROVIDER-WHOLE-WORK.md."
	}
	if event == providerNetworkSignInRejected {
		guidance = "The network sign-in in the state directory's jwt was rejected or has expired. " + providerNetworkSignInGuidance + " A provider slot that could not register starts after a restart."
	}
	if event == providerNetworkSignInQuarantined {
		guidance = "The network sign-in in the state directory's jwt was rejected or has expired and was set aside as " + file + ". The supervisor signs in again with the hotkey, rate limited; `provider auth --operator=<domain>` signs in now."
	}
	if event == providerNetworkTokenRenewalStopped {
		guidance = "Renewal of the network sign-in in the state directory's jwt stopped; it keeps working until it expires. " + providerNetworkSignInGuidance
	}
	if event == providerProxyUdpTcpOnly {
		guidance = "This proxy slot's proxy carries no UDP now (SOCKS5 UDP ASSOCIATE), so the slot exits TCP only, never from this host's address, and fails the network's UDP checks. A proxy that supports UDP ASSOCIATE carries UDP; an extender needs a direct slot."
	}
	if event == providerContractCaptureRequired {
		guidance = "Restore the approved original contract profile, provider key and prepared source custody. Supply --original-contract-capture and --original-contract-capture-sha256. See miner/PROVIDER-WHOLE-WORK.md."
	}
	if extraGuidance != "" {
		if guidance != "" {
			guidance += " "
		}
		guidance += extraGuidance
	}
	record := struct {
		Schema        string                       `json:"schema"`
		Domain        string                       `json:"domain"`
		Event         string                       `json:"event"`
		Provider      uint64                       `json:"provider"`
		ProviderKnown bool                         `json:"provider_known"`
		Cause         string                       `json:"cause"`
		RetryMs       uint64                       `json:"retry_ms"`
		Extender      *providerExtenderObservation `json:"extender,omitempty"`
		Guidance      string                       `json:"guidance,omitempty"`
		File          string                       `json:"file,omitempty"`
	}{Schema: providerDiagnosticSchema, Domain: domain, Event: code, Provider: provider, ProviderKnown: known, Cause: providerDiagnosticCause(err), RetryMs: uint64(retry / time.Millisecond), Extender: extender, Guidance: guidance, File: file}
	raw, encodeErr := json.Marshal(record)
	if encodeErr != nil {
		return // All fields above are scalar; no arbitrary marshaler is invoked.
	}
	self.exporter.Offer(domain, append(raw, '\n'))
}
