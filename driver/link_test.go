package driver

import (
	"testing"
	"time"
)

const usb = "/dev/ttyUSB0"

func seen(state string, operational bool) machineReading {
	reading := machineReading{operational: operational}
	reading.job.State = state

	return reading
}

func portsOf(names ...string) connectionReply {
	var said connectionReply
	said.Options.Ports = names

	return said
}

// moment is one look at an OctoPrint, some seconds after the one before.
type moment struct {
	after   int
	reading machineReading
	ports   []string
	attempt bool
	state   LinkState
}

func TestWhenOctoPrintIsToldToConnect(t *testing.T) {
	t.Parallel()

	offline, lost, opening, up := seen("Offline", false), seen("Offline after error", false),
		seen("Opening serial connection", false), seen("Operational", true)
	there, gone := []string{usb}, []string(nil)

	for name, moments := range map[string][]moment{
		"the printer is switched on": {
			{0, offline, gone, false, LinkOff},
			{5, offline, there, false, LinkConnecting},
			{5, offline, there, true, LinkConnecting},
			{2, opening, there, false, LinkConnecting},
			{5, up, there, false, LinkUp},
		},
		"it is slow to start": {
			{0, offline, gone, false, LinkOff},
			{5, offline, there, false, LinkConnecting},
			{5, offline, there, true, LinkConnecting},
			{5, lost, there, false, LinkConnecting},
			{20, lost, there, true, LinkConnecting},
			{20, lost, there, true, LinkConnecting},
			// Three attempts are all there are.
			{20, lost, there, false, LinkFailed},
			{60, lost, there, false, LinkFailed},
		},
		"somebody disconnects it": {
			{0, up, there, false, LinkUp},
			{5, offline, there, false, LinkApart},
			{60, offline, there, false, LinkApart},
		},
		"somebody disconnects it during an attempt": {
			{0, offline, gone, false, LinkOff},
			{5, offline, there, false, LinkConnecting},
			{5, offline, there, true, LinkConnecting},
			{5, opening, there, false, LinkConnecting},
			{5, offline, there, false, LinkApart},
			{60, offline, there, false, LinkApart},
		},
		"it is on when this program starts": {
			{0, offline, there, false, LinkApart},
			{60, offline, there, false, LinkApart},
		},
		"it is switched off and on": {
			{0, up, there, false, LinkUp},
			{5, lost, gone, false, LinkOff},
			{60, lost, there, false, LinkConnecting},
			{5, lost, there, true, LinkConnecting},
		},
		"it is switched off again before the attempt": {
			{0, offline, gone, false, LinkOff},
			{5, offline, there, false, LinkConnecting},
			{5, offline, gone, false, LinkOff},
			{5, offline, gone, false, LinkOff},
		},
		"its port is there while it is off": {
			{0, up, there, false, LinkUp},
			{5, lost, there, false, LinkFailed},
			{600, lost, there, false, LinkFailed},
		},
		"the computer's own ports are no printer": {
			{0, offline, []string{"/dev/ttyS0", "/dev/ttyAMA0"}, false, LinkOff},
			{5, offline, []string{"/dev/ttyS0", "/dev/ttyAMA0", "/dev/ttyS1"}, false, LinkOff},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			held, now := &link{auto: true}, time.Now()

			for i, one := range moments {
				now = now.Add(time.Duration(one.after) * time.Second)

				attempt := false
				if held.notes(one.reading, now) {
					attempt, _ = held.look(one.reading, portsOf(one.ports...), now)
				}

				if attempt != one.attempt || held.now() != one.state {
					t.Fatalf("moment %d: attempt %v and state %s, expected %v and %s",
						i, attempt, held.now(), one.attempt, one.state)
				}
			}
		})
	}
}

// OctoPrint 2 says Offline after an attempt that failed, and why beside it.
func TestAPressedConnect(t *testing.T) {
	t.Parallel()

	held, now := &link{auto: true}, time.Now()
	offline, lost := seen("Offline", false), seen("Offline", false)
	lost.job.Error = "No more candidates to test"

	for i, one := range []struct {
		after   int
		reading machineReading
		press   bool
		state   LinkState
	}{
		{0, offline, false, LinkApart},
		{5, offline, true, LinkConnecting},
		{1, offline, false, LinkConnecting},
		{5, seen("Detecting serial connection", false), false, LinkConnecting},
		{30, lost, false, LinkFailed},
		{5, lost, true, LinkConnecting},
		{5, seen("Operational", true), false, LinkUp},
		{5, offline, false, LinkApart},
	} {
		now = now.Add(time.Duration(one.after) * time.Second)

		if one.press {
			held.pressed(now)
		} else if held.notes(one.reading, now) {
			held.look(one.reading, portsOf(usb), now)
		}

		if held.now() != one.state {
			t.Fatalf("moment %d: the state is %s, expected %s", i, held.now(), one.state)
		}
	}
}

func TestSomebodyTurnedItOff(t *testing.T) {
	t.Parallel()

	held, now := &link{}, time.Now()

	for i, ports := range [][]string{nil, {usb}, {usb}, {usb}} {
		now = now.Add(10 * time.Second)

		if !held.notes(seen("Offline", false), now) {
			t.Fatal("the ports are not looked at")
		}

		if attempt, _ := held.look(seen("Offline", false), portsOf(ports...), now); attempt {
			t.Fatalf("look %d connects", i)
		}
	}

	if held.now() != LinkApart {
		t.Errorf("the state is %s", held.now())
	}
}

func TestThePortOctoPrintIsToldToUse(t *testing.T) {
	t.Parallel()

	chosen, other := "/dev/ttyAMA0", "/dev/ttyUSB7"

	for name, one := range map[string]struct {
		preference *string
		ports      []string
		port       string
		printers   int
	}{
		"none is set":             {nil, []string{usb, "/dev/ttyS0"}, usb, 1},
		"none is set, and two":    {nil, []string{usb, "/dev/ttyACM0"}, "AUTO", 2},
		"one is set":              {new(usb), []string{usb, other}, usb, 2},
		"the one set is not here": {&other, []string{usb}, usb, 1},
		"the one set is built in": {&chosen, []string{chosen, "/dev/ttyS0"}, chosen, 1},
	} {
		said := portsOf(one.ports...)
		said.Options.PortPreference = one.preference

		if said.port() != one.port || len(said.printers()) != one.printers {
			t.Errorf("%s: port %s, printers %v", name, said.port(), said.printers())
		}
	}
}
