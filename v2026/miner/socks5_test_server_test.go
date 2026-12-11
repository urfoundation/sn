package miner

// A socks5 proxy for the proxy slot tests, on loopback (RFC 1928, RFC 1929):
// method negotiation, with username and password when it is given
// credentials; CONNECT to the targets it allows; and UDP ASSOCIATE with a relay
// of its own, unless it is told to refuse. The relay forwards a datagram to a
// loopback destination from a socket of its own, answers a dns query to any
// other address's port 53 itself, as a resolver there would, and sends nothing
// anywhere else, so nothing a test sends leaves the host. It records each
// datagram a client sent as it arrived, header and all, parsed on its own
// rather than by the code under test.
//
// It uses nothing of the miner's own, so a test of the provider run built on it
// also runs against a miner without proxy slot udp.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/proxy"
)

type testSocks5ServerSettings struct {
	// the username and password the proxy requires; nil requires none
	auth *proxy.Auth
	// the reply to UDP ASSOCIATE: success sets up a relay, any other refuses
	associateReply byte
	// accepts UDP ASSOCIATE and relays nothing
	silentRelay bool
	// names its relay by the unspecified address, as many proxies do
	unspecifiedRelay bool
	// the addresses CONNECT may reach
	connectTargets []string
	// a domain a client may send to, and the loopback address it stands for
	domainTargets map[string]string
}

type testSocks5Server struct {
	settings  testSocks5ServerSettings
	listener  net.Listener
	waitGroup sync.WaitGroup

	// each association once its relay is up
	associations chan *testSocks5Association
	// each UDP ASSOCIATE request, raw
	associateRequests chan []byte
	// each username and password a client offered
	auths chan [2]string

	stateLock       sync.Mutex
	closed          bool
	closers         map[io.Closer]bool
	connectionCount int
}

// One association's relay: the socket the client sends to and the socket
// toward destinations, the only source a destination sees.
type testSocks5Association struct {
	controlConn net.Conn
	clientConn  *net.UDPConn
	egressConn  *net.UDPConn
	// each datagram the client sent, as it arrived
	datagrams chan testSocks5Datagram
	// closes once the control connection has closed
	done chan struct{}

	stateLock  sync.Mutex
	clientAddr *net.UDPAddr
	// a loopback destination, and the domain and port the client named it by
	domainAddrs map[string]testSocks5DomainAddr
}

type testSocks5DomainAddr struct {
	host string
	port int
}

// A client datagram: its raw bytes and the fields of its header.
type testSocks5Datagram struct {
	raw      []byte
	header   []byte
	frag     byte
	addrType byte
	host     string
	port     int
	payload  []byte
}

func newTestSocks5Server(t *testing.T, settings testSocks5ServerSettings) *testSocks5Server {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &testSocks5Server{
		settings:          settings,
		listener:          listener,
		associations:      make(chan *testSocks5Association, 64),
		associateRequests: make(chan []byte, 64),
		auths:             make(chan [2]string, 64),
		closers:           map[io.Closer]bool{},
	}
	server.waitGroup.Add(1)
	go func() {
		defer server.waitGroup.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if !server.track(conn) {
				conn.Close()
				return
			}
			func() {
				server.stateLock.Lock()
				defer server.stateLock.Unlock()
				server.connectionCount += 1
			}()
			server.waitGroup.Add(1)
			go func() {
				defer server.waitGroup.Done()
				defer conn.Close()
				server.serve(conn)
			}()
		}
	}()
	t.Cleanup(server.close)
	return server
}

func (self *testSocks5Server) address() string {
	return self.listener.Addr().String()
}

// The connections the proxy accepted.
func (self *testSocks5Server) connections() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.connectionCount
}

func (self *testSocks5Server) close() {
	self.listener.Close()
	closers := func() []io.Closer {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		closers := make([]io.Closer, 0, len(self.closers))
		for closer := range self.closers {
			closers = append(closers, closer)
		}
		return closers
	}()
	for _, closer := range closers {
		closer.Close()
	}
	self.waitGroup.Wait()
}

// Holds `closer` for the proxy's close; false once the proxy closed.
func (self *testSocks5Server) track(closer io.Closer) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return false
	}
	self.closers[closer] = true
	return true
}

func (self *testSocks5Server) serve(conn net.Conn) {
	read := func(n int) ([]byte, bool) {
		b := make([]byte, n)
		_, err := io.ReadFull(conn, b)
		return b, err == nil
	}
	greeting, ok := read(2)
	if !ok || greeting[0] != 5 {
		return
	}
	methods, ok := read(int(greeting[1]))
	if !ok {
		return
	}
	method := byte(0x00)
	if self.settings.auth != nil {
		method = 0x02
	}
	if !bytes.Contains(methods, []byte{method}) {
		conn.Write([]byte{5, 0xff})
		return
	}
	conn.Write([]byte{5, method})
	if self.settings.auth != nil {
		authHeader, ok := read(2)
		if !ok || authHeader[0] != 1 {
			return
		}
		user, ok := read(int(authHeader[1]))
		if !ok {
			return
		}
		passwordLength, ok := read(1)
		if !ok {
			return
		}
		password, ok := read(int(passwordLength[0]))
		if !ok {
			return
		}
		select {
		case self.auths <- [2]string{string(user), string(password)}:
		default:
		}
		if string(user) != self.settings.auth.User || string(password) != self.settings.auth.Password {
			conn.Write([]byte{1, 1})
			return
		}
		conn.Write([]byte{1, 0})
	}

	request, ok := read(4)
	if !ok || request[0] != 5 {
		return
	}
	host := ""
	switch request[3] {
	case 1, 4:
		addrByteCount := 4
		if request[3] == 4 {
			addrByteCount = 16
		}
		addrBytes, ok := read(addrByteCount)
		if !ok {
			return
		}
		request = append(request, addrBytes...)
		addr, _ := netip.AddrFromSlice(addrBytes)
		host = addr.String()
	case 3:
		length, ok := read(1)
		if !ok {
			return
		}
		name, ok := read(int(length[0]))
		if !ok {
			return
		}
		request = append(append(request, length...), name...)
		host = string(name)
	default:
		return
	}
	portBytes, ok := read(2)
	if !ok {
		return
	}
	request = append(request, portBytes...)
	port := int(binary.BigEndian.Uint16(portBytes))
	switch request[1] {
	case 1:
		self.serveConnect(conn, net.JoinHostPort(host, strconv.Itoa(port)))
	case 3:
		select {
		case self.associateRequests <- request:
		default:
		}
		self.serveAssociate(conn)
	default:
		conn.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
	}
}

func (self *testSocks5Server) serveConnect(conn net.Conn, target string) {
	if !slices.Contains(self.settings.connectTargets, target) {
		conn.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	targetConn, err := net.Dial("tcp", target)
	if err != nil {
		conn.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	if !self.track(targetConn) {
		targetConn.Close()
		return
	}
	defer targetConn.Close()
	conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	self.waitGroup.Add(1)
	go func() {
		defer self.waitGroup.Done()
		io.Copy(targetConn, conn)
		targetConn.Close()
	}()
	io.Copy(conn, targetConn)
	conn.Close()
}

func (self *testSocks5Server) serveAssociate(conn net.Conn) {
	if self.settings.associateReply != 0 {
		conn.Write([]byte{5, self.settings.associateReply, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	loopback := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	clientConn, err := net.ListenUDP("udp4", loopback)
	if err != nil {
		conn.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	egressConn, err := net.ListenUDP("udp4", loopback)
	if err != nil {
		clientConn.Close()
		conn.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	if !self.track(clientConn) || !self.track(egressConn) {
		clientConn.Close()
		egressConn.Close()
		return
	}
	association := &testSocks5Association{
		controlConn: conn,
		clientConn:  clientConn,
		egressConn:  egressConn,
		datagrams:   make(chan testSocks5Datagram, 256),
		done:        make(chan struct{}),
		domainAddrs: map[string]testSocks5DomainAddr{},
	}
	relayAddr := clientConn.LocalAddr().(*net.UDPAddr)
	reply := []byte{5, 0, 0, 1}
	if self.settings.unspecifiedRelay {
		reply = append(reply, 0, 0, 0, 0)
	} else {
		reply = append(reply, relayAddr.IP.To4()...)
	}
	reply = binary.BigEndian.AppendUint16(reply, uint16(relayAddr.Port))
	if _, err := conn.Write(reply); err != nil {
		clientConn.Close()
		egressConn.Close()
		return
	}
	self.waitGroup.Add(2)
	go func() {
		defer self.waitGroup.Done()
		association.relayFromClient(self.settings)
	}()
	go func() {
		defer self.waitGroup.Done()
		association.relayToClient()
	}()
	select {
	case self.associations <- association:
	default:
	}
	// the association lives as long as the control connection
	io.Copy(io.Discard, conn)
	clientConn.Close()
	egressConn.Close()
	close(association.done)
}

// The address the relay sends to destinations from.
func (self *testSocks5Association) egressAddr() *net.UDPAddr {
	return self.egressConn.LocalAddr().(*net.UDPAddr)
}

// Where the client sends from, once it sent a datagram.
func (self *testSocks5Association) client() *net.UDPAddr {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.clientAddr
}

// Ends the association from the proxy's side.
func (self *testSocks5Association) dropControl() {
	self.controlConn.Close()
}

// Sends `header` and `payload` to the client from the relay.
func (self *testSocks5Association) sendToClient(header []byte, payload []byte) error {
	clientAddr := self.client()
	if clientAddr == nil {
		return errors.New("the client sent nothing yet")
	}
	_, err := self.clientConn.WriteToUDP(append(append([]byte(nil), header...), payload...), clientAddr)
	return err
}

func (self *testSocks5Association) relayFromClient(settings testSocks5ServerSettings) {
	buffer := make([]byte, 64*1024)
	for {
		n, from, err := self.clientConn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		datagram, ok := parseTestSocks5Datagram(append([]byte(nil), buffer[:n]...))
		if !ok {
			continue
		}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.clientAddr == nil {
				self.clientAddr = from
			}
		}()
		select {
		case self.datagrams <- datagram:
		default:
		}
		if settings.silentRelay || datagram.frag != 0 {
			continue
		}
		switch datagram.addrType {
		case 1:
			ip := net.ParseIP(datagram.host)
			if ip.IsLoopback() {
				self.egressConn.WriteToUDP(datagram.payload, &net.UDPAddr{IP: ip, Port: datagram.port})
			} else if datagram.port == 53 {
				// the resolver at that address answers
				if answer, ok := testDnsAnswer(datagram.payload); ok {
					self.sendToClient(datagram.header, answer)
				}
			}
		case 3:
			if target, ok := settings.domainTargets[datagram.host]; ok {
				targetAddr, err := net.ResolveUDPAddr("udp4", target)
				if err != nil {
					continue
				}
				func() {
					self.stateLock.Lock()
					defer self.stateLock.Unlock()
					self.domainAddrs[targetAddr.String()] = testSocks5DomainAddr{host: datagram.host, port: datagram.port}
				}()
				self.egressConn.WriteToUDP(datagram.payload, targetAddr)
			}
		}
	}
}

func (self *testSocks5Association) relayToClient() {
	buffer := make([]byte, 64*1024)
	for {
		n, from, err := self.egressConn.ReadFromUDP(buffer)
		if err != nil {
			return
		}
		domainAddr, named := func() (testSocks5DomainAddr, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			domainAddr, ok := self.domainAddrs[from.String()]
			return domainAddr, ok
		}()
		var header []byte
		if named {
			// the sender as the client named it
			header = append([]byte{0, 0, 0, 3, byte(len(domainAddr.host))}, domainAddr.host...)
			header = binary.BigEndian.AppendUint16(header, uint16(domainAddr.port))
		} else {
			header = append([]byte{0, 0, 0, 1}, from.IP.To4()...)
			header = binary.BigEndian.AppendUint16(header, uint16(from.Port))
		}
		self.sendToClient(header, buffer[:n])
	}
}

func parseTestSocks5Datagram(raw []byte) (testSocks5Datagram, bool) {
	if len(raw) < 4 {
		return testSocks5Datagram{}, false
	}
	datagram := testSocks5Datagram{raw: raw, frag: raw[2], addrType: raw[3]}
	position := 4
	switch datagram.addrType {
	case 1, 4:
		addrByteCount := 4
		if datagram.addrType == 4 {
			addrByteCount = 16
		}
		if len(raw) < position+addrByteCount+2 {
			return testSocks5Datagram{}, false
		}
		addr, _ := netip.AddrFromSlice(raw[position : position+addrByteCount])
		datagram.host = addr.String()
		position += addrByteCount
	case 3:
		if len(raw) < position+1 {
			return testSocks5Datagram{}, false
		}
		length := int(raw[position])
		if len(raw) < position+1+length+2 {
			return testSocks5Datagram{}, false
		}
		datagram.host = string(raw[position+1 : position+1+length])
		position += 1 + length
	default:
		return testSocks5Datagram{}, false
	}
	datagram.port = int(binary.BigEndian.Uint16(raw[position:]))
	position += 2
	datagram.header = raw[:position]
	datagram.payload = raw[position:]
	return datagram, true
}

// A resolver's answer to a dns query: the query with QR and RA set.
func testDnsAnswer(query []byte) ([]byte, bool) {
	if len(query) < 12 || query[2]&0x80 != 0 {
		return nil, false
	}
	answer := append([]byte(nil), query...)
	answer[2] |= 0x80
	answer[3] |= 0x80
	return answer, true
}

// A udp destination on loopback. It records each datagram with its sender, and
// answers it with "answer:" before the datagram.
type testUdpDestination struct {
	conn     *net.UDPConn
	received chan testUdpDatagram
}

type testUdpDatagram struct {
	from    string
	payload []byte
}

func newTestUdpDestination(t *testing.T) *testUdpDestination {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	destination := &testUdpDestination{
		conn:     conn,
		received: make(chan testUdpDatagram, 64),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 64*1024)
		for {
			n, from, err := conn.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			payload := append([]byte(nil), buffer[:n]...)
			select {
			case destination.received <- testUdpDatagram{from: from.String(), payload: payload}:
			default:
			}
			conn.WriteToUDP(append([]byte("answer:"), payload...), from)
		}
	}()
	t.Cleanup(func() {
		conn.Close()
		<-done
	})
	return destination
}

func (self *testUdpDestination) addr() *net.UDPAddr {
	return self.conn.LocalAddr().(*net.UDPAddr)
}

// Waits for the next datagram at the destination, failing the test at the
// deadlock backstop.
func (self *testUdpDestination) next(t *testing.T) testUdpDatagram {
	t.Helper()
	select {
	case datagram := <-self.received:
		return datagram
	case <-time.After(20 * time.Second):
		t.Fatal("no datagram reached the destination")
		return testUdpDatagram{}
	}
}

// Waits for a value of `values`, failing the test at the deadlock backstop.
func testReceive[T any](t *testing.T, values <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(20 * time.Second):
		var zero T
		t.Fatalf("%s never came", what)
		return zero
	}
}
