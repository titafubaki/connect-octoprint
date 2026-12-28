package driver

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// OctoPrint announces itself on the local network with multicast DNS (RFC 6762)
// as a service of the type _octoprint._tcp. This file asks for these services
// and reads the answers. It announces nothing itself.

// The parts of DNS this file reads and writes.
const (
	typeA    = 1
	typePTR  = 12
	typeTXT  = 16
	typeSRV  = 33
	classIN  = 1
	mdnsPort = 5353

	headerBytes  = 12
	maxNameBytes = 255
	maxNameJumps = 32
	maxPacket    = 9000
	// maxServices bounds what one search keeps, whatever the network answers.
	maxServices = 64
)

var (
	octoprintService = dnsName{"_octoprint", "_tcp", "local"}
	mdnsGroup        = net.IPv4(224, 0, 0, 251)
)

// dnsName is a name as its labels. A label may hold a dot, because the name of a
// service is a text a person chose.
type dnsName []string

func (n dnsName) key() string { return strings.ToLower(strings.Join(n, "\x00")) }

// service is one OctoPrint as it announces itself.
type service struct {
	// Instance is the name of the announcement.
	Instance string
	Port     uint16
	// Addresses are where it may be reached, the sender of the answer first.
	Addresses []netip.Addr
	// Text are the facts it adds, such as path, version and uuid.
	Text map[string]string
}

// socket is one way to ask: where to send from, and where to.
type socket struct {
	conn net.PacketConn
	to   net.Addr
}

// networkSockets opens two sockets on each network interface. The first gets its
// answers sent to itself alone. The second shares the port of multicast DNS and
// hears what is sent to everybody, which passes firewalls the first does not.
func networkSockets() []socket {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	var opened []socket

	for _, one := range interfaces {
		if one.Flags&net.FlagUp == 0 || one.Flags&net.FlagMulticast == 0 || one.Flags&net.FlagLoopback != 0 {
			continue
		}

		address, ok := ipv4Of(one)
		if !ok {
			continue
		}

		group := &net.UDPAddr{IP: mdnsGroup, Port: mdnsPort}

		if conn, listenErr := net.ListenUDP("udp4", &net.UDPAddr{IP: address}); listenErr == nil {
			opened = append(opened, socket{conn: conn, to: group})
		}

		if conn, listenErr := net.ListenMulticastUDP("udp4", &one, group); listenErr == nil {
			opened = append(opened, socket{conn: conn, to: group})
		}
	}

	return opened
}

func ipv4Of(one net.Interface) (net.IP, bool) {
	addresses, err := one.Addrs()
	if err != nil {
		return nil, false
	}

	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok {
			if ip := network.IP.To4(); ip != nil {
				return ip, true
			}
		}
	}

	return nil, false
}

// askNetwork asks for OctoPrints on the sockets, listens for window, and closes
// the sockets.
func askNetwork(ctx context.Context, sockets []socket, window time.Duration) []service {
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()

	heard := &answers{}

	var reading sync.WaitGroup

	for _, one := range sockets {
		reading.Go(func() { heard.read(one.conn) })
	}

	// Packets get lost, on Wi-Fi above all, so the question is sent again. The
	// later ones also ask for what an answer left out.
	const rounds = 3

	tick := time.NewTicker(window / rounds)
	defer tick.Stop()

	for {
		question := query(heard.questions())
		for _, one := range sockets {
			_, _ = one.conn.WriteTo(question, one.to)
		}

		select {
		case <-tick.C:
			if ctx.Err() == nil {
				continue
			}
		case <-ctx.Done():
		}

		break
	}

	for _, one := range sockets {
		_ = one.conn.Close()
	}

	reading.Wait()

	return heard.services()
}

type question struct {
	name dnsName
	kind uint16
}

// query renders one DNS question message.
func query(questions []question) []byte {
	message := make([]byte, headerBytes)
	_, _ = rand.Read(message[:2])
	binary.BigEndian.PutUint16(message[4:], uint16(len(questions)))

	for _, one := range questions {
		for _, label := range one.name {
			message = append(message, byte(len(label)))
			message = append(message, label...)
		}

		message = append(message, 0)
		message = binary.BigEndian.AppendUint16(message, one.kind)
		message = binary.BigEndian.AppendUint16(message, classIN)
	}

	return message
}

// answers is what the network said so far.
type answers struct {
	mu        sync.Mutex
	instances []dnsName
	hosts     map[string]dnsName
	ports     map[string]uint16
	texts     map[string]map[string]string
	addresses map[string][]netip.Addr
	senders   map[string]netip.Addr
}

func (a *answers) read(conn net.PacketConn) {
	buffer := make([]byte, maxPacket)

	for {
		read, from, err := conn.ReadFrom(buffer)
		if err != nil {
			return
		}

		var sender netip.Addr
		if udp, ok := from.(*net.UDPAddr); ok {
			sender = udp.AddrPort().Addr().Unmap()
		}

		a.take(buffer[:read], sender)
	}
}

// take keeps the records of one answer. A record that does not parse ends the
// reading of its message, and what was read before it stays.
func (a *answers) take(message []byte, sender netip.Addr) {
	if len(message) < headerBytes || message[2]&0x80 == 0 {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.hosts == nil {
		a.hosts, a.ports = map[string]dnsName{}, map[string]uint16{}
		a.texts, a.addresses = map[string]map[string]string{}, map[string][]netip.Addr{}
		a.senders = map[string]netip.Addr{}
	}

	in := &reader{message: message, at: headerBytes}
	count := func(at int) int { return int(binary.BigEndian.Uint16(message[at:])) }

	for range count(4) {
		in.name()
		in.take(4)
	}

	for range count(6) + count(8) + count(10) {
		owner := in.name()
		kind := in.uint16()
		in.take(6) // the class and how long the record holds

		length := int(in.uint16())
		start := in.at
		in.take(length)

		if in.broken {
			return
		}

		a.keep(owner, kind, &reader{message: message[:in.at], at: start}, sender)
	}
}

func (a *answers) keep(owner dnsName, kind uint16, data *reader, sender netip.Addr) {
	key := owner.key()

	switch kind {
	case typePTR:
		instance := data.name()
		if key != octoprintService.key() || data.broken || len(instance) == 0 || len(a.instances) >= maxServices {
			return
		}

		if !slices.ContainsFunc(a.instances, func(held dnsName) bool { return held.key() == instance.key() }) {
			a.instances = append(a.instances, instance)
		}

		if sender.IsValid() {
			a.senders[instance.key()] = sender
		}
	case typeSRV:
		data.take(4) // the priority and the weight

		port := data.uint16()
		if host := data.name(); !data.broken && len(a.hosts) < maxServices {
			a.hosts[key], a.ports[key] = host, port
		}
	case typeTXT:
		if len(a.texts) < maxServices {
			a.texts[key] = data.text()
		}
	case typeA:
		raw := data.take(net.IPv4len)
		if data.broken || (len(a.addresses) >= maxServices && a.addresses[key] == nil) {
			return
		}

		address := netip.AddrFrom4([4]byte(raw))
		if len(a.addresses[key]) < maxServices && !slices.Contains(a.addresses[key], address) {
			a.addresses[key] = append(a.addresses[key], address)
		}
	}
}

// questions are what is still to be asked: always for the services, and for the
// records an answer named and did not carry.
func (a *answers) questions() []question {
	a.mu.Lock()
	defer a.mu.Unlock()

	asked := []question{{name: octoprintService, kind: typePTR}}

	for _, instance := range a.instances {
		key := instance.key()

		if _, ok := a.ports[key]; !ok {
			asked = append(asked, question{name: instance, kind: typeSRV})
		}

		if _, ok := a.texts[key]; !ok {
			asked = append(asked, question{name: instance, kind: typeTXT})
		}
	}

	return asked
}

func (a *answers) services() []service {
	a.mu.Lock()
	defer a.mu.Unlock()

	var found []service

	for _, instance := range a.instances {
		key := instance.key()

		port, ok := a.ports[key]
		if !ok {
			continue
		}

		// The sender goes first: an answer came from there, so it is on a
		// network this server reaches.
		addresses := slices.Clone(a.addresses[a.hosts[key].key()])
		if sender, known := a.senders[key]; known {
			addresses = slices.DeleteFunc(addresses, func(one netip.Addr) bool { return one == sender })
			addresses = append([]netip.Addr{sender}, addresses...)
		}

		found = append(found, service{
			Instance: instance[0], Port: port, Addresses: addresses, Text: a.texts[key],
		})
	}

	return found
}

// reader reads one DNS message. Past the end it is broken, and answers zeros.
type reader struct {
	message []byte
	at      int
	broken  bool
}

func (r *reader) take(count int) []byte {
	if r.broken || count > len(r.message)-r.at {
		r.broken = true

		return make([]byte, min(count, maxPacket))
	}

	taken := r.message[r.at : r.at+count]
	r.at += count

	return taken
}

func (r *reader) uint16() uint16 { return binary.BigEndian.Uint16(r.take(2)) }

// name reads a name, which may end in a jump to an earlier one.
func (r *reader) name() dnsName {
	var (
		labels dnsName
		length int
		after  = -1
	)

	for range maxNameJumps + maxNameBytes {
		size := int(r.take(1)[0])

		switch {
		case r.broken:
			return nil
		case size == 0:
			if after >= 0 {
				r.at = after
			}

			return labels
		case size&0xC0 == 0xC0:
			low := int(r.take(1)[0])
			if after < 0 {
				after = r.at
			}

			r.at = (size&0x3F)<<8 | low
		case size&0xC0 != 0:
			r.broken = true

			return nil
		default:
			length += size + 1
			if length > maxNameBytes {
				r.broken = true

				return nil
			}

			labels = append(labels, string(r.take(size)))
		}
	}

	r.broken = true

	return nil
}

// text reads the facts of a TXT record, which are key=value strings.
func (r *reader) text() map[string]string {
	facts := map[string]string{}

	for !r.broken && r.at < len(r.message) {
		fact := string(r.take(int(r.take(1)[0])))
		if key, value, ok := strings.Cut(fact, "="); ok && !r.broken {
			facts[strings.ToLower(key)] = value
		}
	}

	return facts
}
