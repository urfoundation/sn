package miner

// A udp endpoint through a socks5 proxy's udp relay: UDP ASSOCIATE of RFC 1928
// (§4, §6, §7), with the username and password auth of RFC 1929.
//
// The endpoint opens a tcp control connection to the proxy and negotiates a
// method the way golang.org/x/net/proxy negotiates the slot's tcp: no auth, and
// username and password as well when the proxy settings carry credentials. It
// asks UDP ASSOCIATE from the zero address, since the source the proxy will see
// is not known here (§4), and the reply names the relay. A relay named by the
// unspecified address is at the address the control connection reached, as
// many proxies answer. The one udp socket the endpoint opens is connected to
// the relay and dialed by the control connection's dial, so the proxy sees one
// source and the kernel drops any other sender's datagram.
//
// Each datagram to the relay carries the socks udp header: RSV 0, FRAG 0 and
// the destination. A destination given by name goes as a domain (ATYP 3), which
// the proxy resolves; nothing is looked up on this host. A datagram from the
// relay names its sender, which ReadFrom returns. A fragment (FRAG other than
// 0), or a header that does not parse, is dropped, and nothing is sent
// fragmented.
//
// The association lives only as long as its control connection. When the proxy
// closes it, or it fails, the endpoint closes and its reads and writes fail;
// nothing falls back to a socket of this host's. The association is set up on
// first use rather than by the constructor: an owner that opens the endpoint
// under a lock (connect's nat opens a flow's socket under its udp buffer's
// lock) never waits there on the proxy, and an endpoint closed unused never
// reaches it. The endpoint also closes when its owner's context ends.
//
// Safe for one reader and one writer at once, as a udp socket is. Close and
// the deadlines are safe from any goroutine.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Protocol values of RFC 1928 and RFC 1929.
const (
	socks5Version                   = 0x05
	socks5CommandUdpAssociate       = 0x03
	socks5AddrTypeIpv4              = 0x01
	socks5AddrTypeDomain            = 0x03
	socks5AddrTypeIpv6              = 0x04
	socks5MethodNoAuth              = 0x00
	socks5MethodUserPass            = 0x02
	socks5MethodNoAcceptable        = 0xff
	socks5UserPassVersion           = 0x01
	socks5ReplySuccess              = 0x00
	socks5ReplyNotAllowed           = 0x02
	socks5ReplyCommandNotSupported  = 0x07
	socks5ReplyAddrTypeNotSupported = 0x08
	// RSV, FRAG and ATYP, a domain of 255 bytes with its length, and the port
	socks5UdpMaxHeaderByteCount = 2 + 1 + 1 + 1 + 255 + 2
)

// A reply other than success to UDP ASSOCIATE (RFC 1928 §6).
type socks5ReplyError struct {
	Reply byte
}

func (self *socks5ReplyError) Error() string {
	reason := ""
	switch self.Reply {
	case 0x01:
		reason = "general failure"
	case socks5ReplyNotAllowed:
		reason = "not allowed by the proxy's rules"
	case 0x03:
		reason = "network unreachable"
	case 0x04:
		reason = "host unreachable"
	case 0x05:
		reason = "connection refused"
	case 0x06:
		reason = "ttl expired"
	case socks5ReplyCommandNotSupported:
		reason = "command not supported"
	case socks5ReplyAddrTypeNotSupported:
		reason = "address type not supported"
	default:
		reason = fmt.Sprintf("reply %d", self.Reply)
	}
	return "the proxy refused udp associate: " + reason
}

var errSocks5NoAcceptableMethod = errors.New("the proxy accepted none of the auth methods offered")
var errSocks5AuthRejected = errors.New("the proxy rejected the username and password")
var errSocks5InvalidCredentials = errors.New("a socks5 username is 1 to 255 bytes and its password at most 255")
var errSocks5UdpAssociationDropped = errors.New("the proxy closed the udp association")

// Whether the proxy's refusal holds for these proxy settings, so asking again
// gets the same answer: the command or its address type is not supported, the
// proxy's rules don't allow it, or the credentials are refused. Any other
// failure may pass later.
func socks5UdpRefusalHolds(err error) bool {
	var replyErr *socks5ReplyError
	if errors.As(err, &replyErr) {
		switch replyErr.Reply {
		case socks5ReplyNotAllowed, socks5ReplyCommandNotSupported, socks5ReplyAddrTypeNotSupported:
			return true
		default:
			return false
		}
	}
	return errors.Is(err, errSocks5NoAcceptableMethod) ||
		errors.Is(err, errSocks5AuthRejected) ||
		errors.Is(err, errSocks5InvalidCredentials)
}

// A destination or sender named by its domain, which the proxy resolves
// (ATYP 3).
type socks5UdpDomainAddr struct {
	Host string
	Port int
}

func (self *socks5UdpDomainAddr) Network() string {
	return "udp"
}

func (self *socks5UdpDomainAddr) String() string {
	return net.JoinHostPort(self.Host, strconv.Itoa(self.Port))
}

func defaultSocks5UdpAssociateSettings() *socks5UdpAssociateSettings {
	return &socks5UdpAssociateSettings{
		AssociateTimeout: 15 * time.Second,
		ControlKeepAlive: net.KeepAliveConfig{
			Enable:   true,
			Idle:     30 * time.Second,
			Interval: 15 * time.Second,
			Count:    4,
		},
		DialContext: connect.DefaultConnectSettings().NetDialer().DialContext,
	}
}

// The setup of one association.
type socks5UdpAssociateSettings struct {
	// Bounds the setup: the control connection's connect, the method
	// negotiation and auth, the ASSOCIATE reply and the relay socket. 15 s,
	// connect's ConnectTimeout for a stream dial through the same proxy, so a
	// proxy that stalls fails the association as it fails a stream. Non-positive
	// leaves only the owner's context.
	AssociateTimeout time.Duration
	// The keepalive of the control connection, which carries nothing once the
	// association is up. A probe after 30 s of quiet keeps a nat between here
	// and the proxy from forgetting the connection, and four unanswered probes,
	// about 90 s, end the association with a proxy that is gone; one lost probe
	// never ends it, as the single probe of connect's stream keepalive would. A
	// zero field is Go's default for it; Enable false leaves the dial's own.
	ControlKeepAlive net.KeepAliveConfig
	// Dials the control connection ("tcp") and the relay socket ("udp"). The
	// default is connect's dialer, which reaches the proxy for the slot's tcp;
	// nil is a plain dialer of this host's.
	DialContext connect.DialContextFunction
}

type socks5UdpPacketConn struct {
	ctx           context.Context
	cancel        context.CancelFunc
	proxySettings *connect.ProxySettings
	settings      *socks5UdpAssociateSettings
	// told once when the association fails or drops, not when Close or the
	// owner's context ends it; nil for none
	onFailure func(error)
	// told once when the endpoint closes, for any reason; nil for none
	onClose func()

	startOnce   sync.Once
	failureOnce sync.Once
	// closes when the association's goroutine has ended, after the first use
	runDone chan struct{}
	// closes when the setup has ended; the fields below it are set before
	setupDone   chan struct{}
	setupErr    error
	controlConn net.Conn
	relayConn   net.Conn

	stateLock sync.Mutex
	closed    bool
	// withdraws the close that the owner's context ending starts, so a closed
	// endpoint is not held by that context; nil once it ran
	stopContextClose func() bool
	readDeadline     time.Time
	writeDeadline    time.Time

	readLock     sync.Mutex
	readScratch  []byte
	writeLock    sync.Mutex
	writeScratch []byte
}

// An endpoint through the proxy of `proxySettings`. Nothing is dialed until the
// first read or write.
func newSocks5UdpPacketConn(
	ctx context.Context,
	proxySettings *connect.ProxySettings,
	settings *socks5UdpAssociateSettings,
	onFailure func(error),
	onClose func(),
) *socks5UdpPacketConn {
	cancelCtx, cancel := context.WithCancel(ctx)
	packetConn := &socks5UdpPacketConn{
		ctx:           cancelCtx,
		cancel:        cancel,
		proxySettings: proxySettings,
		settings:      settings,
		onFailure:     onFailure,
		onClose:       onClose,
		runDone:       make(chan struct{}),
		setupDone:     make(chan struct{}),
	}
	stopContextClose := context.AfterFunc(ctx, func() {
		packetConn.Close()
	})
	func() {
		packetConn.stateLock.Lock()
		defer packetConn.stateLock.Unlock()
		if !packetConn.closed {
			packetConn.stopContextClose = stopContextClose
		}
	}()
	return packetConn
}

// Waits for the association until `deadline` (zero for none), starting its
// setup on the first call. The setup has its own bound, AssociateTimeout.
func (self *socks5UdpPacketConn) establish(deadline time.Time) error {
	select {
	case <-self.setupDone:
		return self.setupErr
	default:
	}
	if self.ctx.Err() != nil {
		return net.ErrClosed
	}
	self.startOnce.Do(func() {
		go self.run()
	})
	var timeout <-chan time.Time
	if !deadline.IsZero() {
		wait := time.Until(deadline)
		if wait <= 0 {
			return os.ErrDeadlineExceeded
		}
		timeout = time.After(wait)
	}
	select {
	case <-self.setupDone:
		return self.setupErr
	case <-self.ctx.Done():
		return net.ErrClosed
	case <-timeout:
		return os.ErrDeadlineExceeded
	}
}

// Sets up the association, then holds it for the life of its control
// connection. The proxy sends nothing more on that connection, so the read
// that ends is the association's end.
func (self *socks5UdpPacketConn) run() {
	defer close(self.runDone)
	controlConn, relayConn, err := self.setup()
	if err == nil {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				err = net.ErrClosed
				return
			}
			self.controlConn = controlConn
			self.relayConn = relayConn
			// the deadlines set while the association was set up
			if !self.readDeadline.IsZero() {
				relayConn.SetReadDeadline(self.readDeadline)
			}
			if !self.writeDeadline.IsZero() {
				relayConn.SetWriteDeadline(self.writeDeadline)
			}
		}()
		if err != nil {
			controlConn.Close()
			relayConn.Close()
		}
	}
	self.setupErr = err
	close(self.setupDone)
	if err != nil {
		self.fail(err)
		self.Close()
		return
	}

	buffer := make([]byte, 64)
	for {
		if _, err := controlConn.Read(buffer); err != nil {
			break
		}
	}
	// the proxy's end of the association, told before the endpoint closes, so
	// an owner that sees a read fail already knows
	self.fail(errSocks5UdpAssociationDropped)
	self.Close()
}

// Tells the owner the association failed or dropped, unless the endpoint was
// closed or its owner's context ended, which end it on purpose.
func (self *socks5UdpPacketConn) fail(err error) {
	if self.onFailure == nil || self.ctx.Err() != nil {
		return
	}
	self.failureOnce.Do(func() {
		self.onFailure(err)
	})
}

// The control connection with its method negotiated and UDP ASSOCIATE
// answered, and the relay socket. Each step ends with the setup's bound.
func (self *socks5UdpPacketConn) setup() (returnControlConn net.Conn, returnRelayConn net.Conn, returnErr error) {
	ctx := self.ctx
	if 0 < self.settings.AssociateTimeout {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, self.settings.AssociateTimeout)
		defer cancel()
	}
	dialContext := self.settings.DialContext
	if dialContext == nil {
		dialContext = (&net.Dialer{}).DialContext
	}
	controlConn, err := dialContext(ctx, self.proxySettings.Network, self.proxySettings.Address)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if returnErr != nil {
			controlConn.Close()
		}
	}()
	if tcpConn, ok := controlConn.(*net.TCPConn); ok && self.settings.ControlKeepAlive.Enable {
		// best effort, as a dialer's own keepalive is: a platform that refuses a
		// field keeps the dial's keepalive
		tcpConn.SetKeepAliveConfig(self.settings.ControlKeepAlive)
	}
	// a proxy that stalls the negotiation fails it at the bound
	if deadline, ok := ctx.Deadline(); ok {
		if err := controlConn.SetDeadline(deadline); err != nil {
			return nil, nil, err
		}
	}
	stopDeadline := context.AfterFunc(ctx, func() {
		controlConn.SetDeadline(time.Unix(1, 0))
	})
	stopped := false
	defer func() {
		if !stopped {
			stopDeadline()
		}
	}()

	write := func(b []byte) error {
		_, err := controlConn.Write(b)
		return err
	}
	read := func(n int) ([]byte, error) {
		b := make([]byte, n)
		if _, err := io.ReadFull(controlConn, b); err != nil {
			return nil, err
		}
		return b, nil
	}

	auth := self.proxySettings.Auth
	methods := []byte{socks5MethodNoAuth}
	if auth != nil {
		methods = append(methods, socks5MethodUserPass)
	}
	if err := write(append([]byte{socks5Version, byte(len(methods))}, methods...)); err != nil {
		return nil, nil, err
	}
	methodReply, err := read(2)
	if err != nil {
		return nil, nil, err
	}
	if methodReply[0] != socks5Version {
		return nil, nil, fmt.Errorf("the proxy answered socks version %d", methodReply[0])
	}
	switch methodReply[1] {
	case socks5MethodNoAuth:
	case socks5MethodUserPass:
		if auth == nil {
			return nil, nil, errors.New("the proxy chose username and password, which were not offered")
		}
		if len(auth.User) == 0 || 255 < len(auth.User) || 255 < len(auth.Password) {
			return nil, nil, errSocks5InvalidCredentials
		}
		request := []byte{socks5UserPassVersion, byte(len(auth.User))}
		request = append(request, auth.User...)
		request = append(request, byte(len(auth.Password)))
		request = append(request, auth.Password...)
		if err := write(request); err != nil {
			return nil, nil, err
		}
		authReply, err := read(2)
		if err != nil {
			return nil, nil, err
		}
		if authReply[0] != socks5UserPassVersion {
			return nil, nil, fmt.Errorf("the proxy answered auth version %d", authReply[0])
		}
		if authReply[1] != 0 {
			return nil, nil, errSocks5AuthRejected
		}
	case socks5MethodNoAcceptable:
		return nil, nil, errSocks5NoAcceptableMethod
	default:
		return nil, nil, fmt.Errorf("the proxy chose auth method %d, which was not offered", methodReply[1])
	}

	// from the zero address: the source the proxy will see is not known here
	if err := write([]byte{socks5Version, socks5CommandUdpAssociate, 0, socks5AddrTypeIpv4, 0, 0, 0, 0, 0, 0}); err != nil {
		return nil, nil, err
	}
	replyHeader, err := read(4)
	if err != nil {
		return nil, nil, err
	}
	if replyHeader[0] != socks5Version {
		return nil, nil, fmt.Errorf("the proxy answered socks version %d", replyHeader[0])
	}
	if replyHeader[1] != socks5ReplySuccess {
		return nil, nil, &socks5ReplyError{Reply: replyHeader[1]}
	}
	var relayHost string
	switch replyHeader[3] {
	case socks5AddrTypeIpv4, socks5AddrTypeIpv6:
		addrByteCount := 4
		if replyHeader[3] == socks5AddrTypeIpv6 {
			addrByteCount = 16
		}
		addrBytes, err := read(addrByteCount)
		if err != nil {
			return nil, nil, err
		}
		relayIp, _ := netip.AddrFromSlice(addrBytes)
		relayIp = relayIp.Unmap()
		if relayIp.IsUnspecified() {
			// the relay is at the address the control connection reached
			if tcpAddr, ok := controlConn.RemoteAddr().(*net.TCPAddr); ok {
				relayIp = tcpAddr.AddrPort().Addr().Unmap()
				relayHost = relayIp.String()
			} else if proxyHost, _, err := net.SplitHostPort(self.proxySettings.Address); err == nil {
				relayHost = proxyHost
			} else {
				return nil, nil, err
			}
		} else {
			relayHost = relayIp.String()
		}
	case socks5AddrTypeDomain:
		lengthBytes, err := read(1)
		if err != nil {
			return nil, nil, err
		}
		domainBytes, err := read(int(lengthBytes[0]))
		if err != nil {
			return nil, nil, err
		}
		relayHost = string(domainBytes)
	default:
		return nil, nil, fmt.Errorf("the proxy named its relay with address type %d", replyHeader[3])
	}
	portBytes, err := read(2)
	if err != nil {
		return nil, nil, err
	}
	relayPort := binary.BigEndian.Uint16(portBytes)
	if relayHost == "" || relayPort == 0 {
		return nil, nil, errors.New("the proxy named no relay")
	}

	relayConn, err := dialContext(ctx, "udp", net.JoinHostPort(relayHost, strconv.Itoa(int(relayPort))))
	if err != nil {
		return nil, nil, err
	}
	// the association outlives the setup's bound
	stopped = true
	if !stopDeadline() {
		// the bound, or the endpoint, ended as the setup did
		relayConn.Close()
		return nil, nil, ctx.Err()
	}
	if err := controlConn.SetDeadline(time.Time{}); err != nil {
		relayConn.Close()
		return nil, nil, err
	}
	return controlConn, relayConn, nil
}

func (self *socks5UdpPacketConn) ReadFrom(b []byte) (int, net.Addr, error) {
	if err := self.establish(self.deadlines(true)); err != nil {
		return 0, nil, err
	}
	self.readLock.Lock()
	defer self.readLock.Unlock()
	// room for the header beside a payload as long as b, so a payload is
	// truncated only where a socket would truncate it
	if len(self.readScratch) < len(b)+socks5UdpMaxHeaderByteCount {
		self.readScratch = make([]byte, len(b)+socks5UdpMaxHeaderByteCount)
	}
	for {
		n, err := self.relayConn.Read(self.readScratch)
		if err != nil {
			return 0, nil, err
		}
		sourceAddr, payload, ok := parseSocks5UdpDatagram(self.readScratch[:n])
		if !ok {
			// a fragment, or a header that does not parse
			continue
		}
		return copy(b, payload), sourceAddr, nil
	}
}

func (self *socks5UdpPacketConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	if err := self.establish(self.deadlines(false)); err != nil {
		return 0, err
	}
	self.writeLock.Lock()
	defer self.writeLock.Unlock()
	datagram, err := appendSocks5UdpHeader(self.writeScratch[:0], addr)
	if err != nil {
		return 0, err
	}
	datagram = append(datagram, b...)
	self.writeScratch = datagram
	if _, err := self.relayConn.Write(datagram); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (self *socks5UdpPacketConn) Close() error {
	var controlConn net.Conn
	var relayConn net.Conn
	var stopContextClose func() bool
	alreadyClosed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return true
		}
		self.closed = true
		controlConn = self.controlConn
		relayConn = self.relayConn
		stopContextClose = self.stopContextClose
		self.stopContextClose = nil
		return false
	}()
	if alreadyClosed {
		return nil
	}
	if stopContextClose != nil {
		stopContextClose()
	}
	self.cancel()
	if controlConn != nil {
		controlConn.Close()
	}
	if relayConn != nil {
		relayConn.Close()
	}
	if self.onClose != nil {
		self.onClose()
	}
	return nil
}

// The relay socket's address, or an unspecified one before the association.
func (self *socks5UdpPacketConn) LocalAddr() net.Addr {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.relayConn == nil {
		return &net.UDPAddr{}
	}
	return self.relayConn.LocalAddr()
}

func (self *socks5UdpPacketConn) SetDeadline(t time.Time) error {
	if err := self.SetReadDeadline(t); err != nil {
		return err
	}
	return self.SetWriteDeadline(t)
}

func (self *socks5UdpPacketConn) SetReadDeadline(t time.Time) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return net.ErrClosed
	}
	self.readDeadline = t
	if self.relayConn != nil {
		return self.relayConn.SetReadDeadline(t)
	}
	return nil
}

func (self *socks5UdpPacketConn) SetWriteDeadline(t time.Time) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return net.ErrClosed
	}
	self.writeDeadline = t
	if self.relayConn != nil {
		return self.relayConn.SetWriteDeadline(t)
	}
	return nil
}

// The read deadline, or the write deadline.
func (self *socks5UdpPacketConn) deadlines(read bool) time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if read {
		return self.readDeadline
	}
	return self.writeDeadline
}

// Appends the socks udp header that sends a datagram to `addr`: an ip address,
// unmapped, as ATYP 1 or 4, and a name as a domain (ATYP 3) for the proxy to
// resolve.
func appendSocks5UdpHeader(b []byte, addr net.Addr) ([]byte, error) {
	// RSV and FRAG
	b = append(b, 0, 0, 0)
	appendAddrPort := func(addrPort netip.AddrPort) ([]byte, error) {
		ip := addrPort.Addr().Unmap().WithZone("")
		switch {
		case ip.Is4():
			b = append(b, socks5AddrTypeIpv4)
		case ip.Is6():
			b = append(b, socks5AddrTypeIpv6)
		default:
			return nil, fmt.Errorf("no socks5 address for %s", addr)
		}
		b = append(b, ip.AsSlice()...)
		return binary.BigEndian.AppendUint16(b, addrPort.Port()), nil
	}
	appendDomain := func(host string, port int) ([]byte, error) {
		if len(host) == 0 || 255 < len(host) || port < 0 || 0xffff < port {
			return nil, fmt.Errorf("no socks5 address for %s", addr)
		}
		b = append(b, socks5AddrTypeDomain, byte(len(host)))
		b = append(b, host...)
		return binary.BigEndian.AppendUint16(b, uint16(port)), nil
	}
	switch v := addr.(type) {
	case *net.UDPAddr:
		return appendAddrPort(v.AddrPort())
	case *socks5UdpDomainAddr:
		return appendDomain(v.Host, v.Port)
	case nil:
		return nil, errors.New("no destination")
	default:
		host, portText, err := net.SplitHostPort(v.String())
		if err != nil {
			return nil, err
		}
		port, err := strconv.Atoi(portText)
		if err != nil || port < 0 || 0xffff < port {
			return nil, fmt.Errorf("no socks5 address for %s", addr)
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			return appendAddrPort(netip.AddrPortFrom(ip, uint16(port)))
		}
		return appendDomain(host, port)
	}
}

// The sender and payload of a datagram from the relay. Not ok for a fragment
// or a header that does not parse.
func parseSocks5UdpDatagram(datagram []byte) (net.Addr, []byte, bool) {
	if len(datagram) < 4 || datagram[2] != 0 {
		return nil, nil, false
	}
	switch datagram[3] {
	case socks5AddrTypeIpv4, socks5AddrTypeIpv6:
		addrByteCount := 4
		if datagram[3] == socks5AddrTypeIpv6 {
			addrByteCount = 16
		}
		if len(datagram) < 4+addrByteCount+2 {
			return nil, nil, false
		}
		ip, _ := netip.AddrFromSlice(datagram[4 : 4+addrByteCount])
		port := binary.BigEndian.Uint16(datagram[4+addrByteCount:])
		return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip.Unmap(), port)), datagram[4+addrByteCount+2:], true
	case socks5AddrTypeDomain:
		if len(datagram) < 5 {
			return nil, nil, false
		}
		hostByteCount := int(datagram[4])
		if hostByteCount == 0 || len(datagram) < 5+hostByteCount+2 {
			return nil, nil, false
		}
		host := string(datagram[5 : 5+hostByteCount])
		port := binary.BigEndian.Uint16(datagram[5+hostByteCount:])
		return &socks5UdpDomainAddr{Host: host, Port: int(port)}, datagram[5+hostByteCount+2:], true
	default:
		return nil, nil, false
	}
}
