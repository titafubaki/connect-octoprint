package driver_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"

	"github.com/titafubaki/connect-octoprint/driver"
)

func (o *octoprint) last() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	if len(o.sent) == 0 {
		return ""
	}

	return o.sent[len(o.sent)-1]
}

func TestTheMachineMoves(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null"), answers: map[string]string{}}
	session, _ := connect(t, fake.start(t, profiles))

	for _, one := range []struct {
		verb connectorapi.Capability
		args map[string]string
		want string
	}{
		{"core.command.home", nil, `/api/printer/printhead {"axes":["x","y","z"],"command":"home"}`},
		{"core.command.home", map[string]string{"axis": "XY"}, `/api/printer/printhead {"axes":["x","y"],"command":"home"}`},
		{"core.command.move", map[string]string{"feedrate": "3000", "x": "-10"},
			`/api/printer/printhead {"command":"jog","speed":3000,"x":-10}`},
		{"core.command.move", map[string]string{"feedrate": "3000", "x": "1", "y": "0.1"},
			`/api/printer/printhead {"command":"jog","speed":3000,"x":1,"y":0.1}`},
		{"core.command.move_z", map[string]string{"feedrate": "600", "distance": "10"},
			`/api/printer/printhead {"command":"jog","speed":600,"z":10}`},
		{"core.command.move_e", map[string]string{"feedrate": "300", "length": "-5"},
			`/api/printer/tool {"amount":-5,"command":"extrude","speed":300}`},
		{"core.command.disable_steppers", nil, `/api/printer/command {"command":"M84"}`},
		{"core.command.send_gcode", map[string]string{"gcode": " m117 Hello "}, `/api/printer/command {"command":"m117 Hello"}`},
	} {
		do(t, session, one.verb, one.args)

		if got := fake.last(); got != "POST "+one.want {
			t.Errorf("%s %v sent %s", one.verb, one.args, got)
		}
	}

	_, err := session.Do(t.Context(), connectorapi.Command{
		Verb: "core.command.move", Args: map[string]string{"feedrate": "3000"},
	})
	if err == nil {
		t.Error("a move without a distance was sent")
	}
}

// The server lets such a move through, because it knows only what the driver
// offers for every printer.
func TestAMoveIsNotLongerThanItsAxis(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null"), answers: map[string]string{}}
	session, _ := connect(t, fake.start(t, profiles))

	for _, cmd := range []connectorapi.Command{
		{Verb: "core.command.move", Args: map[string]string{"feedrate": "3000", "x": "5000"}},
		{Verb: "core.command.move", Args: map[string]string{"feedrate": "3000", "y": "-5000"}},
		{Verb: "core.command.move_z", Args: map[string]string{"feedrate": "600", "distance": "250.1"}},
		{Verb: "core.command.set_nozzle_temperature", Args: map[string]string{"nozzle_temperature": "50", "tool": "7"}},
	} {
		if result, err := session.Do(t.Context(), cmd); err == nil {
			t.Errorf("%s %v was answered with %+v", cmd.Verb, cmd.Args, result)
		}
	}

	if sent := fake.last(); sent != "" {
		t.Errorf("OctoPrint was sent %s", sent)
	}

	do(t, session, "core.command.move_z", map[string]string{"feedrate": "600", "distance": "-250"})
}

func TestGCodeThatIsNeverSent(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null"), answers: map[string]string{}}
	session, _ := connect(t, fake.start(t, profiles))

	for _, line := range []string{
		"", "hello", "@pause", "G", "N1 G28", "G28\nM30 a.gco", "M117 Größe",
		"M28 a.gco", "m29", "M030 a.gco", "M30.1", "M997", "M997;now", "D3",
	} {
		result, err := session.Do(t.Context(), connectorapi.Command{
			Verb: "core.command.send_gcode", Args: map[string]string{"gcode": line},
		})
		if err == nil {
			t.Errorf("%q was answered with %+v", line, result)
		}
	}

	if sent := fake.last(); sent != "" {
		t.Errorf("OctoPrint was sent %s", sent)
	}
}

const (
	carded = `{"temperature":{},"state":{"flags":{"operational":true,"ready":true,"sdReady":true}}}`
	// The names OctoPrint 1 makes of the files in a folder of the card.
	card = `{"files":[
		{"name":"cube.gco","display":"/Big cube.gcode","path":"cube.gco","origin":"sdcard","type":"machinecode","size":17},
		{"name":"parts/a.gco","display":"parts/a.gco","path":"parts/a.gco","origin":"sdcard","type":"machinecode","size":3},
		{"name":"parts/old/b.gco","display":"parts/old/b.gco","path":"parts/old/b.gco","origin":"sdcard","type":"machinecode"}]}`
)

func TestTheCardIsAStorage(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: carded, job: job("null", "null"), answers: map[string]string{
		"/api/files/sdcard?force=true&recursive=true": card,
		"/api/files/sdcard?recursive=true":            card,
	}}
	session, held := connect(t, fake.start(t, profiles))
	files, _ := connectorapi.Files(session)
	manager, _ := connectorapi.Manages(session)
	uploads, _ := connectorapi.Uploads(session)

	storages, err := files.Storages(t.Context())
	if err != nil || len(storages) != 2 || storages[1].Name != "sdcard" || !storages[1].ReadOnly {
		t.Fatalf("the storages are %+v, %v", storages, err)
	}

	for path, want := range map[string][]string{
		"sdcard":           {"sdcard/cube.gco", "sdcard/parts"},
		"/sdcard/parts":    {"sdcard/parts/a.gco", "sdcard/parts/old"},
		"sdcard/parts/old": {"sdcard/parts/old/b.gco"},
		"sdcard/cube.gco":  nil,
	} {
		listing, listErr := files.List(t.Context(), path)
		if listErr != nil {
			t.Fatalf("%s: %v", path, listErr)
		}

		var got []string
		for _, entry := range listing.Entries {
			got = append(got, entry.Path)
		}

		if !slices.Equal(got, want) || listing.Directory.Path != strings.Trim(path, "/") {
			t.Errorf("%s lists %+v", path, listing)
		}
	}

	if _, err = files.List(t.Context(), "sdcard/none.gco"); !errors.Is(err, connectorapi.ErrNothingAtPath) {
		t.Errorf("a file that is not there was answered with %v", err)
	}

	do(t, session, "core.command.start_print", map[string]string{"path": "/sdcard/parts/a.gco"})

	if got := fake.last(); got != `POST /api/files/sdcard/parts/a.gco {"command":"select","print":true}` {
		t.Errorf("the print was started with %s", got)
	}

	if err = manager.DeleteFile(t.Context(), "sdcard/cube.gco"); err != nil || fake.last() != "DELETE /api/files/sdcard/cube.gco" {
		t.Errorf("the file was deleted with %s, %v", fake.last(), err)
	}

	err = errors.Join(manager.DeleteFolder(t.Context(), "sdcard/parts"), manager.CreateFolder(t.Context(), "sdcard/new"))
	if !errors.Is(err, connectorapi.ErrFileChangeRefused) || fake.last() != "DELETE /api/files/sdcard/cube.gco" {
		t.Errorf("a folder of the card was changed: %v, %s", err, fake.last())
	}

	err = uploads.Send(t.Context(), connectorapi.Upload{Path: "sdcard/x.gcode", Content: gcode(1)})
	if !errors.Is(err, connectorapi.ErrTransferRefused) {
		t.Errorf("an upload to the card ended with %v", err)
	}

	// The card is taken out.
	fake.set(flags("ready"), job("null", "null"))
	held.wait(t, "/temperature/bed", "20.1")

	if storages, _ = files.Storages(t.Context()); len(storages) != 1 {
		t.Errorf("the card is gone and the storages are %+v", storages)
	}
}

func TestAPrintFromTheCard(t *testing.T) {
	t.Parallel()

	for _, origin := range []string{"sdcard", "printer"} {
		fake := &octoprint{
			printer: flags("printing"), job: strings.Replace(job("40", "50"), `"local"`, `"`+origin+`"`, 1),
		}
		_, held := connect(t, fake.start(t, profiles))
		held.wait(t, "/job/path", `"/sdcard/a.gcode"`)
	}
}

// The settings of 0.3.0 had fields for keys. A server that still sends them must
// not stop the program, and nothing of them is used.
func TestTheOldKeysAreNotUsed(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null")}
	address := fake.start(t, profiles)

	settings, err := driver.DecodeSettings(json.RawMessage(
		`{"api_key":"` + key + `","printers":{"` + unit + `":{"api_key":"` + key + `"}}}`))
	if err != nil {
		t.Fatal(err)
	}

	built, err := driver.New(settings, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = built.Connect(t.Context(), at(address), built.Baseline()); !errors.Is(err, driver.ErrKey) {
		t.Errorf("the dial ends with %v", err)
	}
}

func TestTheStateNamesTheCamera(t *testing.T) {
	t.Parallel()

	fake := &octoprint{printer: flags("ready"), job: job("null", "null"), answers: map[string]string{
		"/api/settings": `{"webcam":{"webcamEnabled":true,"streamUrl":"/webcam/?action=stream",
			"snapshotUrl":"http://127.0.0.1:8080/?action=snapshot"}}`,
	}}
	address := fake.start(t, profiles)
	session, _ := connect(t, address)

	result, err := session.Do(t.Context(), connectorapi.Command{Verb: "core.command.send_state_info"})
	if err != nil {
		t.Fatal(err)
	}

	var said struct {
		Data struct {
			Answer string `json:"answer"`
		} `json:"data"`
	}

	_ = json.Unmarshal(result.Raw, &said)

	want := "State: IDLE\nCamera stream: " + address + "/webcam/?action=stream\nCamera still: " + address + "/webcam/?action=snapshot"
	if said.Data.Answer != want {
		t.Errorf("the answer is %q", said.Data.Answer)
	}
}

// OctoPrint takes a paused print from the card for a running one, once.
func TestAPauseFromTheCardHolds(t *testing.T) {
	t.Parallel()

	fromCard := strings.Replace(job("40", "50"), `"local"`, `"sdcard"`, 1)
	fake := &octoprint{printer: flags("printing"), job: fromCard, answers: map[string]string{}}
	session, held := connect(t, fake.start(t, profiles))
	held.wait(t, "/job/path", `"/sdcard/a.gcode"`)

	pauses := func() int {
		fake.mu.Lock()
		defer fake.mu.Unlock()

		return len(fake.sent)
	}

	do(t, session, "core.command.pause_print", nil)

	for deadline := time.Now().Add(3 * time.Second); pauses() < 2 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}

	if pauses() != 2 {
		t.Fatalf("the pause was asked for %d times", pauses())
	}

	// A person who resumes means it.
	do(t, session, "core.command.pause_print", nil)
	fake.set(flags("paused"), fromCard)
	time.Sleep(600 * time.Millisecond)
	do(t, session, "core.command.resume_print", nil)
	fake.set(flags("printing"), fromCard)
	time.Sleep(time.Second)

	if got := fake.last(); pauses() != 4 || !strings.Contains(got, "resume") {
		t.Errorf("after the resume OctoPrint was sent %s", got)
	}
}
