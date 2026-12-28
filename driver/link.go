package driver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// An OctoPrint runs on a machine of its own, which often stays on while the
// printer is off. When the printer is switched on, its serial port appears and
// nobody tells OctoPrint to connect. This file does.
//
// Only a port that appears starts it. A printer that somebody disconnected in
// OctoPrint has its port all the time and stays disconnected, and so does one
// that prints from its own card: opening the port restarts some boards.
//
// Some boards take their power from the USB cable, so their port is there while
// the printer is off. Then nothing appears, and OctoPrint connects when somebody
// presses Connect, has the printer's page open, or starts a print. The web app
// itself offers no print while a printer is offline, but a queue or a slicer may.

const (
	// linkEvery is how often a disconnected OctoPrint is asked for its ports.
	linkEvery = 4 * time.Second
	// linkSettle is how long a printer gets to start before the first attempt.
	linkSettle = 4 * time.Second
	// linkAgain is the pause between two attempts, and linkTries how many there
	// are. OctoPrint itself takes up to half a minute to give one up.
	linkAgain = 20 * time.Second
	linkTries = 3
	// startPatience is how long a print waits for the printer to be connected. The
	// server gives up on an answer after half a minute.
	startPatience = 24 * time.Second
	// startLook is how often it looks meanwhile.
	startLook = time.Second
	// anyPort leaves the choice of the port to OctoPrint.
	anyPort = "AUTO"
)

// LinkState says how it stands between an OctoPrint and its printer.
type LinkState string

// The states of the link.
const (
	// LinkUp is an OctoPrint that talks to its printer.
	LinkUp LinkState = "up"
	// LinkOff is one that sees no printer: it is off, or its cable is out.
	LinkOff LinkState = "off"
	// LinkApart is one that sees a printer and is not connected to it.
	LinkApart LinkState = "apart"
	// LinkConnecting is one that connects, or is about to.
	LinkConnecting LinkState = "connecting"
	// LinkFailed is one whose last attempt came to nothing.
	LinkFailed LinkState = "failed"
)

var (
	// errNoSession reports a printer whose OctoPrint this server does not reach.
	errNoSession = errors.New("the server has no connection to this OctoPrint")
	// errNoPort reports an OctoPrint that sees no printer.
	errNoPort = errors.New("OctoPrint sees no printer. Switch the printer on and check its USB cable")
	// errNotReached reports a printer that did not answer OctoPrint.
	errNotReached = &refusal{
		Status: http.StatusConflict, Reason: "OctoPrint could not connect to the printer. Is it switched on?",
	}
)

// link is the memory about one OctoPrint and its printer. The driver keeps it
// across sessions, as it keeps the prints.
type link struct {
	mu    sync.Mutex
	state LinkState
	// ports are the ones of the last look while nothing was connected, and seen
	// says that there was one.
	ports []string
	seen  bool
	// looked is when, left how many attempts there still are and next when.
	looked time.Time
	left   int
	next   time.Time
	// tried is when the last attempt began, and asked that a person wanted it.
	tried time.Time
	asked bool
	// auto says that this driver connects by itself.
	auto bool
}

// connectionReply is what OctoPrint says about its serial ports. OctoPrint 2
// answers in the same form to a caller that names no version.
type connectionReply struct {
	Options struct {
		Ports          []string `json:"ports"`
		Baudrates      []int    `json:"baudrates"`
		PortPreference *string  `json:"portPreference"`
		BaudPreference *int     `json:"baudratePreference"`
	} `json:"options"`
}

// chosen is the port set in OctoPrint, while it is plugged in.
func (r connectionReply) chosen() string {
	if chosen := r.Options.PortPreference; chosen != nil && slices.Contains(r.Options.Ports, *chosen) {
		return *chosen
	}

	return ""
}

// port is the one OctoPrint is told to use: the one set there, or the only one a
// printer can be on. Left alone, OctoPrint tries every port the computer has
// with every speed, which can take minutes.
func (r connectionReply) port() string {
	if chosen := r.chosen(); chosen != "" {
		return chosen
	}

	if printers := r.printers(); len(printers) == 1 {
		return printers[0]
	}

	return anyPort
}

// printers are the ports a printer can be on. The serial ports a computer has
// built in are there whether a printer is or not, so one counts only when it is
// the port set in OctoPrint.
func (r connectionReply) printers() []string {
	return slices.DeleteFunc(slices.Clone(r.Options.Ports), func(port string) bool {
		name := port[strings.LastIndexByte(port, '/')+1:]
		builtIn := strings.HasPrefix(name, "ttyS") || strings.HasPrefix(name, "ttyAMA") || strings.HasPrefix(name, "rfcomm")

		return builtIn && port != r.chosen()
	})
}

// notes takes in one reading, and reports whether the ports are to be looked at.
func (l *link) notes(reading machineReading, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	switch {
	case reading.operational:
		l.state, l.ports, l.seen, l.left, l.asked = LinkUp, nil, false, 0, false

		return false
	case reading.state() == stateBusy:
		l.state = LinkConnecting

		return false
	// Somebody pressed Disconnect in OctoPrint while an attempt was running. One
	// that failed ends with an error, and one that just began shows nothing yet.
	case l.left > 0 && l.left < linkTries && !reading.failed() && now.Sub(l.tried) > linkSettle:
		l.left = 0
	}

	if now.Sub(l.looked) < linkEvery {
		return false
	}

	l.looked = now

	return true
}

// look takes in the ports, and reports whether OctoPrint is to connect now, and
// what is new: the first look since the printer went, or a port that appeared.
func (l *link) look(reading machineReading, said connectionReply, now time.Time) (attempt bool, news string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	ports := said.printers()

	if !l.seen {
		news = "OctoPrint is not connected to its printer"
	} else if slices.ContainsFunc(ports, func(port string) bool { return !slices.Contains(l.ports, port) }) {
		news = "a printer was plugged in or switched on"

		if l.auto {
			l.left, l.next = linkTries, now.Add(linkSettle)
		}
	}

	l.ports, l.seen = ports, true

	switch {
	case len(ports) == 0:
		l.state, l.left = LinkOff, 0
	case l.left > 0:
		l.state = LinkConnecting

		if !now.Before(l.next) {
			l.left--
			l.tried, l.next = now, now.Add(linkAgain)

			return true, news
		}
	case l.asked && now.Sub(l.tried) < linkSettle:
		// OctoPrint shows nothing of the attempt yet.
	case reading.failed():
		l.state = LinkFailed
	default:
		l.state = LinkApart
	}

	return false, news
}

func (l *link) now() LinkState {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.state
}

// pressed is a person's own attempt. It ends the ones this driver had planned.
func (l *link) pressed(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.state, l.left, l.tried, l.asked = LinkConnecting, 0, now, true
}

// follow looks after the link with each reading.
func (s *Session) follow(ctx context.Context, reading machineReading) {
	now := time.Now()
	if !s.link.notes(reading, now) {
		return
	}

	said, err := s.connection(ctx)
	if err != nil {
		return // the next look may work, and a dead OctoPrint shows in the readings
	}

	attempt, news := s.link.look(reading, said, now)
	if news != "" {
		s.log.InfoContext(ctx, news, "address", s.api.base.String(), "ports", said.printers())
	}

	if !attempt {
		return
	}

	if err = s.reach(ctx, said); err != nil {
		s.log.WarnContext(ctx, "OctoPrint did not take the order to connect to its printer",
			"address", s.api.base.String(), "error", err.Error())

		return
	}

	s.log.InfoContext(ctx, "told OctoPrint to connect to its printer",
		"address", s.api.base.String(), "port", said.port())
}

func (s *Session) connection(ctx context.Context) (connectionReply, error) {
	var said connectionReply

	return said, s.api.get(ctx, &said, "connection")
}

// reach tells OctoPrint to connect to its printer. It answers at once and
// connects afterwards.
func (s *Session) reach(ctx context.Context, said connectionReply) error {
	order := map[string]any{"command": "connect", "port": said.port()}

	if speed := said.Options.BaudPreference; speed != nil && slices.Contains(said.Options.Baudrates, *speed) {
		order["baudrate"] = *speed
	}

	err := s.api.post(ctx, order, "connection")
	if refusedWith(err, http.StatusForbidden) {
		return fmt.Errorf("the person who pressed Allow may not connect a printer in OctoPrint: %w", err)
	}

	return err
}

// reachNow is reach for a person who asks. It leaves out a printer that is off.
func (s *Session) reachNow(ctx context.Context) error {
	said, err := s.connection(ctx)
	if err != nil {
		return err
	}

	if len(said.printers()) == 0 {
		return errNoPort
	}

	if err = s.reach(ctx, said); err != nil {
		return err
	}

	s.link.pressed(time.Now())

	select {
	case s.nudge <- struct{}{}:
	default:
	}

	return nil
}

// ready waits until the printer can take a print from the given storage, and
// connects it first where OctoPrint did not.
func (s *Session) ready(ctx context.Context, storage string) error {
	reading, err := readMachine(ctx, s.api)
	if err != nil || reading.operational {
		return err
	}

	if reading.state() != stateBusy {
		if err = s.reachNow(ctx); errors.Is(err, errNoPort) {
			return &refusal{Status: http.StatusConflict, Reason: errNoPort.Error()}
		} else if err != nil {
			return err
		}
	}

	look := time.NewTicker(startLook)
	defer look.Stop()

	for began := time.Now(); time.Since(began) < startPatience; {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-look.C:
		}

		if reading, err = readMachine(ctx, s.api); err != nil {
			return err
		}

		flags := reading.printer.State.Flags

		switch {
		case reading.operational && flags.Ready && (storage != cardName || flags.SDReady):
			return nil
		case reading.failed() && time.Since(began) > linkSettle:
			return errNotReached
		}
	}

	if reading.operational {
		return nil // OctoPrint says itself what is missing, such as the card
	}

	return errNotReached
}

// Reach connects one OctoPrint to its printer now.
func (d *Driver) Reach(ctx context.Context, unit string) error {
	session := d.sessionOf(unit)
	if session == nil {
		return errNoSession
	}

	return session.reachNow(ctx)
}

// Links is how it stands with each printer whose OctoPrint this server reaches.
func (d *Driver) Links() map[string]LinkState {
	d.mu.Lock()
	defer d.mu.Unlock()

	states := map[string]LinkState{}

	for unit, session := range d.sessions {
		if state := session.link.now(); state != "" {
			states[unit] = state
		}
	}

	return states
}

func (d *Driver) sessionOf(unit string) *Session {
	d.mu.Lock()
	defer d.mu.Unlock()

	return d.sessions[unit]
}

func (d *Driver) linkOf(unit string) *link {
	d.mu.Lock()
	defer d.mu.Unlock()

	held, ok := d.links[unit]
	if !ok {
		held = &link{auto: d.auto}
		d.links[unit] = held
	}

	return held
}

// opened and ended keep the list of the sessions that run.
func (d *Driver) opened(unit string, session *Session) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.sessions[unit] = session
}

func (d *Driver) ended(unit string, session *Session) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.sessions[unit] == session {
		delete(d.sessions, unit)
	}
}
