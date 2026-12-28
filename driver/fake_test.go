package driver_test

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
	"github.com/prusa3d/prusa-connect/sdk/connectorapi/connectorapitest"

	"github.com/titafubaki/connect-octoprint/driver"
)

// octoprint is a fake that answers with what a case put in it. The bodies are
// cut from the answers of OctoPrint 1.11.8.
type octoprint struct {
	mu      sync.Mutex
	printer string // empty answers 409, as OctoPrint does with no printer
	job     string
	down    bool
	calls   []string
	// answers are the bodies of other GET requests, by path and query.
	answers map[string]string
	// sent is what was posted, "path body", and answered with success.
	sent []string
	// key is the key it takes, the one of these tests when it is empty.
	key string
	// takes is what one posted order changes, by its path.
	takes map[string]func(o *octoprint, body string)
}

const (
	key = "the-key"

	profiles = `{"profiles":{"_default":{"model":"Generic RepRap Printer","default":true,"current":true,
		"volume":{"width":220,"depth":220,"height":250},"heatedBed":true,
		"extruder":{"count":1,"nozzleDiameter":0.4,"sharedNozzle":false}}}}`
	bedless = `{"profiles":{"x":{"model":"Ender-3 V2","default":true,"current":true,"heatedBed":false,
		"extruder":{"count":1}}}}`
)

func flags(set string) string {
	return `{"temperature":{"tool0":{"actual":21.34,"target":0.0},"bed":{"actual":20.1,"target":null}},
		"state":{"text":"x","flags":{"operational":true,"` + set + `":true}}}`
}

func job(completion, printTime string) string {
	return `{"job":{"file":{"name":"a.gcode","display":"a.gcode","path":"a.gcode","origin":"local","size":10}},
		"progress":{"completion":` + completion + `,"printTime":` + printTime + `,"printTimeLeft":null},"state":"x"}`
}

func (o *octoprint) set(printer, job string) {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.printer, o.job = printer, job
}

func (o *octoprint) start(t *testing.T, profiles string) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)

		o.mu.Lock()
		defer o.mu.Unlock()

		wanted := o.key
		if wanted == "" {
			wanted = key
		}

		o.calls = append(o.calls, r.Method+" "+r.URL.EscapedPath())

		switch {
		case o.down:
			w.WriteHeader(http.StatusBadGateway)
		case r.Header.Get("X-Api-Key") != wanted:
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/api/version":
			_, _ = io.WriteString(w, `{"api":"0.1","server":"1.11.8","text":"OctoPrint 1.11.8"}`)
		case r.URL.Path == "/api/printerprofiles":
			_, _ = io.WriteString(w, profiles)
		case r.URL.Path == "/api/printer" && o.printer != "":
			_, _ = io.WriteString(w, o.printer)
		case r.URL.Path == "/api/job" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, o.job)
		case r.Method == http.MethodGet && o.answers[r.URL.RequestURI()] != "":
			_, _ = io.WriteString(w, o.answers[r.URL.RequestURI()])
		case r.Method != http.MethodGet && o.answers != nil:
			o.sent = append(o.sent, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))

			if takes := o.takes[r.URL.Path]; takes != nil {
				takes(o, string(body))
			}

			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"Printer is not operational"}`)
		}
	}))
	t.Cleanup(server.Close)

	return server.URL
}

func dial(t *testing.T, address, apiKey string) (connectorapi.Session, error) {
	t.Helper()

	built, err := driver.New(driver.Settings{
		Directory: holding(t, apiKey), PollInterval: "500ms", Timeout: "2s",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	return built.Connect(t.Context(), at(address), built.Baseline())
}

// unit is the printer of these tests.
const unit = "U1"

// holding is the directory of a program that an OctoPrint gave a key.
func holding(t *testing.T, apiKey string) string {
	t.Helper()

	directory := t.TempDir()

	if apiKey != "" {
		if err := os.WriteFile(filepath.Join(directory, "keys.json"), []byte(`{"`+unit+`":"`+apiKey+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return directory
}

func at(address string) connectorapi.Endpoint {
	return connectorapi.Endpoint{Address: address, Options: map[string]string{"unit_uid": unit}}
}

func connect(t *testing.T, address string) (connectorapi.Session, *tree) {
	t.Helper()

	session, err := dial(t, address, key)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = session.Close() })

	return session, watch(session)
}

func TestContract(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("printing"), job: job("5.2", "12")}
	address := fake.start(t, profiles)

	built, err := driver.New(driver.Settings{Directory: holding(t, key)}, nil)
	if err != nil {
		t.Fatal(err)
	}

	connectorapitest.RunDriverContract(t, func(*testing.T) connectorapitest.Subject {
		return connectorapitest.Subject{
			Driver: built, Endpoint: at(address),
			Connectable: true, SafeVerb: "core.command.send_state_info",
		}
	})
}

func TestTheStateFollowsOctoPrint(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct{ printer, job, want string }{
		"ready":            {flags("ready"), job("null", "null"), `"IDLE"`},
		"printing":         {flags("printing"), job("1", "1"), `"PRINTING"`},
		"cancelling":       {flags("cancelling"), job("1", "1"), `"PRINTING"`},
		"finishing":        {flags("finishing"), job("100", "1"), `"PRINTING"`},
		"paused":           {flags("paused"), job("1", "1"), `"PAUSED"`},
		"an error":         {flags("error"), job("null", "null"), `"ERROR"`},
		"nothing connects": {"", `{"state":"Offline"}`, `"OFFLINE"`},
		"after an error":   {"", `{"state":"Offline after error"}`, `"OFFLINE"`},
		"a serial error":   {"", `{"state":"Error: no more ports"}`, `"ERROR"`},
		"it connects":      {"", `{"state":"Detecting serial connection"}`, `"BUSY"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &octoprint{printer: one.printer, job: one.job}
			_, held := connect(t, fake.start(t, profiles))
			held.wait(t, "/state", one.want)
		})
	}
}

func TestAPrintEndsTheWayItEnded(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct{ printer, job, state, outcome string }{
		"finished":     {flags("ready"), job("100.0", "60"), `"FINISHED"`, `"finished"`},
		"cancelled":    {flags("ready"), job("0", "null"), `"STOPPED"`, `"cancelled"`},
		"a fault":      {flags("error"), job("40", "60"), `"ERROR"`, `"failed"`},
		"power is cut": {"", `{"state":"Offline after error"}`, `"OFFLINE"`, `"failed"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := &octoprint{printer: flags("printing"), job: job("40.7", "60")}
			_, held := connect(t, fake.start(t, profiles))
			held.wait(t, "/state", `"PRINTING"`)
			held.wait(t, "/job/progress", "40")

			fake.set(one.printer, one.job)
			held.wait(t, "/job/outcome", one.outcome)
			held.wait(t, "/state", one.state)
		})
	}
}

// The same file twice in a minute is two prints.
func TestTheSameFileAgainIsAnotherPrint(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("printing"), job: job("40", "20")}
	_, held := connect(t, fake.start(t, profiles))
	held.wait(t, "/state", `"PRINTING"`)

	first := held.get("/job/id")

	fake.set(flags("ready"), job("0", "null"))
	held.wait(t, "/state", `"STOPPED"`)
	fake.set(flags("printing"), job("0", "0"))
	held.wait(t, "/state", `"PRINTING"`)

	second := held.get("/job/id")
	if first == second || second == "" {
		t.Fatalf("the prints have the ids %q and %q", first, second)
	}

	if outcome := held.get("/job/outcome"); outcome != "null" {
		t.Errorf("the second print starts with the outcome %s", outcome)
	}

	// A restart between two readings, seen only by the time that went back.
	fake.set(flags("printing"), job("30", "50"))
	held.wait(t, "/job/time_printing", "50")
	fake.set(flags("printing"), job("0", "1"))
	held.wait(t, "/job/time_printing", "1")

	if held.get("/job/id") == second {
		t.Error("a print that began again kept its id")
	}
}

func TestTemperaturesGoWithThePrinter(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null")}
	_, held := connect(t, fake.start(t, profiles))
	held.wait(t, "/tools/0/nozzle_temp", "21.3")
	held.wait(t, "/temperature/bed", "20.1")

	fake.set("", `{"state":"Offline"}`)
	held.wait(t, "/tools/0/nozzle_temp", "null")
	held.wait(t, "/temperature/bed", "null")
}

func TestAPrinterWithNoHeatedBedOffersNone(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null")}
	session, _ := connect(t, fake.start(t, bedless))

	if caps, _ := session.Capabilities(); caps.Has("core.command.set_bed_temperature") {
		t.Error("the bed can be heated")
	}

	if model := session.Identity().Model; model != "Ender-3 V2" {
		t.Errorf("the model is %q", model)
	}
}

func TestAConnectionThatCannotWorkSaysWhy(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null")}
	address := fake.start(t, profiles)

	moved := httptest.NewServer(http.RedirectHandler(address, http.StatusMovedPermanently))
	t.Cleanup(moved.Close)

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html>")
	}))
	t.Cleanup(page.Close)

	for name, one := range map[string]struct {
		address, key string
		want         error
	}{
		"no key":        {address, "", driver.ErrKey},
		"a wrong key":   {address, "wrong", driver.ErrKey},
		"a redirect":    {moved.URL, key, driver.ErrAddress},
		"no address":    {"", key, driver.ErrAddress},
		"a serial port": {"file:///dev/ttyUSB0", key, driver.ErrAddress},
		"another page":  {page.URL, key, driver.ErrUnreachable},
		"nobody there":  {"127.0.0.1:1", key, driver.ErrUnreachable},
	} {
		if _, err := dial(t, one.address, one.key); !errors.Is(err, one.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestASessionEndsWhenOctoPrintIsGone(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null")}

	session, err := dial(t, fake.start(t, profiles), key)
	if err != nil {
		t.Fatal(err)
	}

	fake.mu.Lock()
	fake.down = true
	fake.mu.Unlock()

	timeout := time.After(10 * time.Second)

	for {
		select {
		case _, open := <-session.State():
			if !open {
				return
			}
		case <-timeout:
			t.Fatal("the session is still open")
		}
	}
}

func TestARefusedCommandCarriesOctoPrintsWords(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null")}
	session, _ := connect(t, fake.start(t, profiles))

	result, err := session.Do(t.Context(), connectorapi.Command{
		Verb: "core.command.start_print", Args: map[string]string{"path": "/local/sub dir/a#1.gcode"},
	})
	if err != nil || result.OK || result.MachineReason != "Printer is not operational" {
		t.Fatalf("got %+v, %v", result, err)
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()

	if want := "POST /api/files/local/sub%20dir/a%231.gcode"; !strings.Contains(strings.Join(fake.calls, "\n"), want) {
		t.Errorf("no %s in %v", want, fake.calls)
	}
}

func TestAPrinterThatIsOffIsLoggedOnce(t *testing.T) {
	var written strings.Builder

	made, err := driver.New(driver.Settings{Directory: holding(t, key)}, slog.New(slog.NewTextHandler(&written, nil)))
	if err != nil {
		t.Fatal(err)
	}

	fake := &octoprint{down: true}
	endpoint := at(fake.start(t, profiles))

	for range 3 {
		if _, err = made.Connect(t.Context(), endpoint, made.Baseline()); err == nil {
			t.Fatal("an OctoPrint that answers 502 connected")
		}
	}

	if lines := strings.Count(written.String(), "cannot connect"); lines != 1 {
		t.Errorf("three dials that failed alike wrote %d lines:\n%s", lines, written.String())
	}
}

func TestTheRemainingTimeIsReported(t *testing.T) {
	t.Parallel()

	left := strings.Replace(job("40", "50"), `"printTimeLeft":null`, `"printTimeLeft":75`, 1)
	fake := &octoprint{printer: flags("printing"), job: left}
	_, held := connect(t, fake.start(t, profiles))
	held.wait(t, "/job/time_remaining", "75")

	// OctoPrint has no estimate, so the old one must not stay.
	fake.set(flags("printing"), job("41", "51"))
	held.wait(t, "/job/time_remaining", "null")
}
