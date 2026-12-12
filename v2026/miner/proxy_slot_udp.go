package miner

// The udp of a proxy slot (owner 2026-12-09: "Add socks upd assocaite to the
// miner where the proxy supports it. if the proxy doesn't support it, then the
// proxy must be tcp only").
//
// A proxy slot's space egresses through its socks5 proxy, and connect sends the
// udp of a proxied space only through a packet endpoint its owner supplies, or
// not at all (connect net_proxy_packet_path.go). The slot supplies one as its
// device's provider dial seam (sdk DeviceLocalSettings.ProviderDialContextSettings),
// which the exit nat's udp takes beside the slot's proxy: each exit flow is a
// udp association of its own through the proxy (socks5_udp_associate.go), so
// the exit's udp leaves from the proxy's relay as its tcp leaves from the
// proxy. The space's own carriers keep no udp, and the provider extender role
// stays off in a proxy slot (run.go).
//
// The slot carries udp only once the proxy proved it can: a UDP ASSOCIATE the
// proxy accepted, and a dns query through the relay that a resolver answered.
// Until then, and from the moment the proxy refuses (reply 0x07 or any other
// error) or one of the slot's associations fails or drops, the slot is tcp
// only: the endpoint is refused at once, every association of the slot is
// closed, and nothing is sent from this host's own address. A refusal that
// holds for the proxy settings (socks5UdpRefusalHolds) is not asked again in
// this run. Any other cause is checked again, backing off, and the slot carries
// udp again once a check passes.
//
// Safe for concurrent use.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The endpoint of a slot that carries no udp now. It wraps connect's error for
// a proxied space with no udp path, which says nothing about the destination.
var errProxySlotUdpTcpOnly = fmt.Errorf("the slot's proxy carries no udp now: %w", connect.ErrExtenderPacketCarrierUnavailable)

// A check whose dns query no resolver answered through the relay.
var errProxySlotUdpRelaySilent = errors.New("no answer came back through the proxy's udp relay")

// What a proxy slot carries.
type proxySlotUdpMode int

const (
	// the first check has not ended: tcp only
	proxySlotUdpChecking proxySlotUdpMode = iota
	// udp through the proxy's relay, and tcp
	proxySlotUdpEnabled
	// tcp only
	proxySlotUdpTcpOnly
)

func defaultProxySlotUdpSettings() *proxySlotUdpSettings {
	return &proxySlotUdpSettings{
		socks5UdpAssociateSettings: *defaultSocks5UdpAssociateSettings(),
		ProbeTimeout:               10 * time.Second,
		ProbeResendTimeout:         2 * time.Second,
		ProbeResolverAddrs:         []string{"1.1.1.1:53", "8.8.8.8:53"},
		ReprobeTimeout:             10 * time.Second,
		ReprobeMaxTimeout:          30 * time.Minute,
	}
}

// The udp check of a proxy slot.
type proxySlotUdpSettings struct {
	// the setup of each association; a test's egress dialer, when the run has
	// one, stands in for its dial
	socks5UdpAssociateSettings
	// How long the check waits, once its association is up, for a resolver's
	// answer through the relay. 10 s: a resolver answers the query from cache,
	// within a round trip through the proxy. Non-positive waits for none, so
	// the check fails.
	ProbeTimeout time.Duration
	// How long the check waits for an answer before it sends its query again,
	// so one lost datagram does not fail it. Non-positive sends it once.
	ProbeResendTimeout time.Duration
	// The dns resolvers, as ip:port, that the check queries through the relay.
	// It asks for the root's name servers, which every resolver answers and
	// which names nothing of the slot's, and any one answer proves the relay.
	// Two public resolvers of separate operators, at port 53, which a proxy's
	// relay passes where it passes any udp.
	ProbeResolverAddrs []string
	// The wait before the next check after a failure that may pass later. It
	// doubles after each check that fails, up to ReprobeMaxTimeout, and starts
	// again from here once a check passes. 10 s, so a proxy that restarted
	// carries udp again soon. Non-positive checks no more after a failure.
	ReprobeTimeout time.Duration
	// The longest wait between checks. 30 minutes, so a proxy that never
	// relays costs little. Non-positive keeps the wait at ReprobeTimeout.
	ReprobeMaxTimeout time.Duration
}

type proxySlotUdp struct {
	ctx               context.Context
	cancel            context.CancelFunc
	proxySettings     *connect.ProxySettings
	settings          *proxySlotUdpSettings
	associateSettings *socks5UdpAssociateSettings
	// told of each change of mode, with its cause and the wait before the next
	// check (0 for none); called by the run loop alone, never under a lock
	report func(mode proxySlotUdpMode, cause error, retry time.Duration)
	// an association of the slot failed or dropped, and the slot became tcp
	// only: the run loop reports it and checks again
	failures chan error
	done     chan struct{}

	stateLock sync.Mutex
	mode      proxySlotUdpMode
	closed    bool
	// the endpoints the slot handed out and that are not closed yet
	packetConns map[*socks5UdpPacketConn]bool
}

// The udp of the slot of `proxySettings`, checking the proxy from the start.
// `dialContext` dials the proxy, as a test's egress dialer does; nil is
// connect's dialer of this host.
func newProxySlotUdp(
	ctx context.Context,
	proxySettings *connect.ProxySettings,
	settings *proxySlotUdpSettings,
	dialContext connect.DialContextFunction,
	report func(mode proxySlotUdpMode, cause error, retry time.Duration),
) *proxySlotUdp {
	cancelCtx, cancel := context.WithCancel(ctx)
	associateSettings := settings.socks5UdpAssociateSettings
	if dialContext != nil {
		associateSettings.DialContext = dialContext
	}
	slotUdp := &proxySlotUdp{
		ctx:               cancelCtx,
		cancel:            cancel,
		proxySettings:     proxySettings,
		settings:          settings,
		associateSettings: &associateSettings,
		report:            report,
		failures:          make(chan error, 1),
		done:              make(chan struct{}),
		mode:              proxySlotUdpChecking,
		packetConns:       map[*socks5UdpPacketConn]bool{},
	}
	go slotUdp.run()
	return slotUdp
}

// The device's provider dial seam of the slot: the slot's endpoint for the
// exit's udp, beside the stream dial of `testEgressDialer` when there is one.
// With no stream dial, the exit's tcp goes through the slot's proxy as before.
func (self *proxySlotUdp) providerDialContextSettings(testEgressDialer *connect.DialContextSettings) *connect.DialContextSettings {
	dialContextSettings := &connect.DialContextSettings{
		PacketConnFactory: self.openPacketConn,
	}
	if testEgressDialer != nil {
		dialContextSettings.DialContext = testEgressDialer.DialContext
	}
	return dialContextSettings
}

// An endpoint through the proxy's relay while the slot carries udp, else the
// refusal. Nothing is dialed here: the endpoint sets up its association on
// first use (connect's nat opens the endpoint under its udp buffer's lock).
func (self *proxySlotUdp) openPacketConn(ctx context.Context) (net.PacketConn, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.mode != proxySlotUdpEnabled {
		return nil, errProxySlotUdpTcpOnly
	}
	var packetConn *socks5UdpPacketConn
	packetConn = newSocks5UdpPacketConn(self.ctx, self.proxySettings, self.associateSettings, self.associationFailed, func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.packetConns, packetConn)
	})
	self.packetConns[packetConn] = true
	return packetConn, nil
}

// One of the slot's associations failed or dropped: the slot is tcp only at
// once, with every association closed, and the run loop checks again.
func (self *proxySlotUdp) associationFailed(cause error) {
	packetConns := self.setTcpOnly()
	if packetConns == nil {
		return
	}
	for _, packetConn := range packetConns {
		packetConn.Close()
	}
	select {
	case self.failures <- cause:
	default:
	}
}

// Makes a slot that carries udp tcp only, returning its endpoints to close,
// or nil when it carried no udp.
func (self *proxySlotUdp) setTcpOnly() []*socks5UdpPacketConn {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.mode != proxySlotUdpEnabled {
		return nil
	}
	self.mode = proxySlotUdpTcpOnly
	packetConns := make([]*socks5UdpPacketConn, 0, len(self.packetConns))
	for packetConn := range self.packetConns {
		packetConns = append(packetConns, packetConn)
	}
	clear(self.packetConns)
	return packetConns
}

// Sets the mode a check came to, reporting whether it changed.
func (self *proxySlotUdp) setMode(mode proxySlotUdpMode) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.mode == mode {
		return false
	}
	self.mode = mode
	return true
}

// Checks the proxy, carries udp while it passes, and checks again after a
// failure that may pass later.
func (self *proxySlotUdp) run() {
	defer close(self.done)
	reprobeTimeout := self.settings.ReprobeTimeout
	// the wait before the next check, which doubles up to the cap;
	// non-positive checks no more
	nextReprobeTimeout := func() time.Duration {
		timeout := reprobeTimeout
		if timeout < self.settings.ReprobeMaxTimeout {
			reprobeTimeout = min(2*timeout, self.settings.ReprobeMaxTimeout)
		}
		return timeout
	}
	// false when the slot ends, or when it checks no more
	wait := func(timeout time.Duration) bool {
		if timeout <= 0 {
			<-self.ctx.Done()
			return false
		}
		select {
		case <-self.ctx.Done():
			return false
		case <-time.After(timeout):
			return true
		}
	}
	for {
		probeConn, err := self.probe()
		if self.ctx.Err() != nil {
			probeConn.Close()
			return
		}
		if err == nil {
			// the check's association closes after the slot carries udp, so
			// a proxy that sees it close sees a slot that carries udp
			self.setMode(proxySlotUdpEnabled)
			probeConn.Close()
			reprobeTimeout = self.settings.ReprobeTimeout
			self.notify(proxySlotUdpEnabled, nil, 0)
			var cause error
			select {
			case <-self.ctx.Done():
				return
			case cause = <-self.failures:
			}
			// associationFailed made the slot tcp only
			timeout := nextReprobeTimeout()
			self.notify(proxySlotUdpTcpOnly, cause, max(0, timeout))
			if !wait(timeout) {
				return
			}
			continue
		}
		probeConn.Close()
		timeout := nextReprobeTimeout()
		if socks5UdpRefusalHolds(err) {
			// asked again only by a restart
			timeout = 0
		}
		// a check that fails again stays quiet until checks stop
		if self.setMode(proxySlotUdpTcpOnly) || timeout <= 0 {
			self.notify(proxySlotUdpTcpOnly, err, max(0, timeout))
		}
		if !wait(timeout) {
			return
		}
	}
}

func (self *proxySlotUdp) notify(mode proxySlotUdpMode, cause error, retry time.Duration) {
	if self.report != nil {
		self.report(mode, cause, retry)
	}
}

// Checks that the proxy carries udp: a UDP ASSOCIATE it accepts, then a dns
// query through the relay that one of the resolvers answers. The endpoint is
// the caller's to close.
func (self *proxySlotUdp) probe() (*socks5UdpPacketConn, error) {
	probeConn := newSocks5UdpPacketConn(self.ctx, self.proxySettings, self.associateSettings, nil, nil)
	// the association first: its refusal decides whether to ask again
	if err := probeConn.establish(time.Time{}); err != nil {
		return probeConn, err
	}
	resolverAddrs := []netip.AddrPort{}
	for _, resolverAddr := range self.settings.ProbeResolverAddrs {
		if addrPort, err := netip.ParseAddrPort(resolverAddr); err == nil {
			resolverAddrs = append(resolverAddrs, netip.AddrPortFrom(addrPort.Addr().Unmap(), addrPort.Port()))
		}
	}
	if len(resolverAddrs) == 0 {
		return probeConn, errors.New("no resolver to check the proxy's udp relay with")
	}
	// a query for the root's name servers, with an id no one else knows
	query := make([]byte, 2, 17)
	if _, err := io.ReadFull(rand.Reader, query); err != nil {
		return probeConn, err
	}
	query = append(query, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x01)
	answers := func(from net.Addr, response []byte) bool {
		udpAddr, ok := from.(*net.UDPAddr)
		if !ok {
			return false
		}
		addrPort := udpAddr.AddrPort()
		fromResolver := false
		for _, resolverAddr := range resolverAddrs {
			if netip.AddrPortFrom(addrPort.Addr().Unmap(), addrPort.Port()) == resolverAddr {
				fromResolver = true
				break
			}
		}
		return fromResolver && 12 <= len(response) && response[0] == query[0] && response[1] == query[1] && response[2]&0x80 != 0
	}

	deadline := time.Now().Add(self.settings.ProbeTimeout)
	buffer := make([]byte, 2048)
	for time.Now().Before(deadline) {
		for _, resolverAddr := range resolverAddrs {
			if _, err := probeConn.WriteTo(query, net.UDPAddrFromAddrPort(resolverAddr)); err != nil {
				return probeConn, err
			}
		}
		resendTime := deadline
		if 0 < self.settings.ProbeResendTimeout {
			if nextSendTime := time.Now().Add(self.settings.ProbeResendTimeout); nextSendTime.Before(deadline) {
				resendTime = nextSendTime
			}
		}
		if err := probeConn.SetReadDeadline(resendTime); err != nil {
			return probeConn, err
		}
		for {
			n, from, err := probeConn.ReadFrom(buffer)
			if err != nil {
				var netErr net.Error
				if errors.As(err, &netErr) && netErr.Timeout() {
					break
				}
				return probeConn, err
			}
			if answers(from, buffer[:n]) {
				return probeConn, nil
			}
		}
	}
	return probeConn, errProxySlotUdpRelaySilent
}

// Ends the check and every association of the slot, and refuses the endpoint
// from now on.
func (self *proxySlotUdp) close() {
	self.cancel()
	<-self.done
	packetConns := func() []*socks5UdpPacketConn {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		packetConns := make([]*socks5UdpPacketConn, 0, len(self.packetConns))
		for packetConn := range self.packetConns {
			packetConns = append(packetConns, packetConn)
		}
		clear(self.packetConns)
		return packetConns
	}()
	for _, packetConn := range packetConns {
		packetConn.Close()
	}
}

// The udp check of the run's proxy slots.
func (self providerRunSettings) proxySlotUdpSettings() *proxySlotUdpSettings {
	if self.proxyUdp != nil {
		return self.proxyUdp
	}
	return defaultProxySlotUdpSettings()
}

// Tells the person running the provider what a proxy slot carries now: a line
// on stderr and a diagnostics record. The proxy's address names the slot; its
// credentials are never written.
func reportProxySlotUdp(output *providerDiagnostics, index uint64, proxySettings *connect.ProxySettings, mode proxySlotUdpMode, cause error, retry time.Duration) {
	switch mode {
	case proxySlotUdpEnabled:
		fmt.Fprintf(os.Stderr, "provider %d proxy %s: UDP goes through the proxy (SOCKS5 UDP ASSOCIATE)\n", index, proxySettings.Address)
		output.observe(providerProxyUdpEnabled, index, true, nil, 0, nil)
	case proxySlotUdpTcpOnly:
		next := "a restart of the provider checks the proxy again"
		if 0 < retry {
			next = fmt.Sprintf("the proxy is checked again in %s", retry)
		}
		fmt.Fprintf(os.Stderr, "provider %d proxy %s: TCP only, no UDP: %v (%s)\n", index, proxySettings.Address, cause, next)
		output.observe(providerProxyUdpTcpOnly, index, true, cause, retry, nil)
	}
}
