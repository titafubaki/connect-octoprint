package driver_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
)

const (
	unplugged = `{"current":{"state":"Offline"},"options":{"ports":[],"baudrates":[250000,115200],
		"portPreference":null,"baudratePreference":null}}`
	plugged = `{"current":{"state":"Offline"},"options":{"ports":["/dev/ttyUSB0"],"baudrates":[250000,115200],
		"portPreference":"/dev/ttyUSB0","baudratePreference":115200}}`
	order = `POST /api/connection {"baudrate":115200,"command":"connect","port":"/dev/ttyUSB0"}`
)

// switchable is an OctoPrint whose printer is off. An order to connect works
// once the printer is there.
func switchable() *octoprint {
	return &octoprint{
		job: `{"state":"Offline"}`, answers: map[string]string{"/api/connection": unplugged},
		takes: map[string]func(*octoprint, string){"/api/connection": func(o *octoprint, _ string) {
			o.printer, o.job = flags("ready"), job("null", "null")
		}},
	}
}

func (o *octoprint) switchOn() {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.answers["/api/connection"] = plugged
}

func (o *octoprint) orders() []string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return slices.Clone(o.sent)
}

func TestAPrinterThatIsSwitchedOnConnects(t *testing.T) {
	t.Parallel()

	fake := switchable()
	_, held := connect(t, fake.start(t, profiles))
	held.wait(t, "/state", `"OFFLINE"`)

	fake.switchOn()
	held.wait(t, "/state", `"IDLE"`)

	if sent := fake.orders(); len(sent) != 1 || sent[0] != order {
		t.Errorf("OctoPrint got %q", sent)
	}
}

func TestAPrintConnectsThePrinterFirst(t *testing.T) {
	t.Parallel()

	fake := switchable()
	session, held := connect(t, fake.start(t, profiles))
	held.wait(t, "/state", `"OFFLINE"`)

	start := connectorapi.Command{Verb: "core.command.start_print", Args: map[string]string{"path": "/local/a.gcode"}}

	// A printer that is off is no failure of the server, so the answer says so.
	result, err := session.Do(t.Context(), start)
	if err != nil || result.OK || !strings.Contains(result.MachineReason, "Switch the printer on") {
		t.Fatalf("got %+v, %v", result, err)
	}

	fake.switchOn()

	if result, err = session.Do(t.Context(), start); err != nil || !result.OK {
		t.Fatalf("got %+v, %v", result, err)
	}

	want := []string{order, `POST /api/files/local/a.gcode {"command":"select","print":true}`}
	if sent := fake.orders(); !slices.Equal(sent, want) {
		t.Errorf("OctoPrint got %q", sent)
	}
}

func TestAPrinterThatDoesNotAnswerGetsNoPrint(t *testing.T) {
	t.Parallel()

	fake := switchable()
	fake.takes["/api/connection"] = func(o *octoprint, _ string) { o.job = `{"state":"Offline after error"}` }

	session, _ := connect(t, fake.start(t, profiles))
	fake.switchOn()

	result, err := session.Do(t.Context(), connectorapi.Command{
		Verb: "core.command.start_print", Args: map[string]string{"path": "/local/a.gcode"},
	})
	if err != nil || result.OK || !strings.Contains(result.MachineReason, "could not connect to the printer") {
		t.Fatalf("got %+v, %v", result, err)
	}

	if sent := strings.Join(fake.orders(), "\n"); strings.Contains(sent, "/api/files") {
		t.Errorf("the print was sent anyway:\n%s", sent)
	}
}
