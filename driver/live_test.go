package driver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
	"github.com/prusa3d/prusa-connect/sdk/connectorapi/connectorapitest"

	"github.com/titafubaki/connect-octoprint/driver"
)

// The tests in this file need a real OctoPrint with a printer that may heat and
// print, such as its own virtual printer. They print and delete files, so never
// point them at a machine somebody uses:
//
//	OCTOPRINT_URL=http://127.0.0.1:5000 OCTOPRINT_KEY=... go test ./driver -run Live -v
func live(t *testing.T) (*driver.Driver, connectorapi.Endpoint) {
	t.Helper()

	address, key := os.Getenv("OCTOPRINT_URL"), os.Getenv("OCTOPRINT_KEY")
	if address == "" {
		t.Skip("OCTOPRINT_URL is not set")
	}

	built, err := driver.New(driver.Settings{Directory: holding(t, key), PollInterval: "500ms"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	return built, at(address)
}

func TestLiveContract(t *testing.T) {
	built, endpoint := live(t)

	connectorapitest.RunDriverContract(t, func(*testing.T) connectorapitest.Subject {
		return connectorapitest.Subject{
			Driver: built, Endpoint: endpoint, Connectable: true, SafeVerb: "core.command.send_state_info",
		}
	})
}

// tree is the state as the server would hold it.
type tree struct {
	mu     sync.Mutex
	values map[string]string
	states []string
	log    []string
}

func watch(session connectorapi.Session) *tree {
	held := &tree{values: map[string]string{}}

	go func() {
		for patch := range session.State() {
			held.mu.Lock()

			if value := string(patch.Value); held.values[patch.Path] != value {
				held.values[patch.Path] = value

				if patch.Path == "/state" {
					held.states = append(held.states, value)
				}

				if strings.HasPrefix(patch.Path, "/job") || patch.Path == "/state" {
					held.log = append(held.log, patch.Path+"="+value)
				}
			}

			held.mu.Unlock()
		}
	}()

	return held
}

func (h *tree) get(path string) string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.values[path]
}

func (h *tree) wait(t *testing.T, path, want string) {
	t.Helper()

	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if h.get(path) == want {
			return
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	t.Fatalf("%s is %s and never became %s\n%s", path, h.values[path], want, strings.Join(h.log, "\n"))
}

// text is a file in memory.
type text []byte

func (f text) Size() int64 { return int64(len(f)) }

func (f text) Open(_ context.Context, offset int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f[offset:])), nil
}

func gcode(lines int) text {
	out := &bytes.Buffer{}
	out.WriteString("G28\n")

	for i := range lines {
		fmt.Fprintf(out, "G1 X%d Y%d F3000\nG4 P20\n", i%200, i%150)
	}

	return out.Bytes()
}

func do(t *testing.T, session connectorapi.Session, verb connectorapi.Capability, args map[string]string) {
	t.Helper()

	result, err := session.Do(t.Context(), connectorapi.Command{Verb: verb, Args: args})
	if err != nil || !result.OK {
		t.Fatalf("%s: %+v, %v", verb, result, err)
	}
}

func TestLivePrint(t *testing.T) {
	built, endpoint := live(t)

	session, err := built.Connect(t.Context(), endpoint, built.Baseline())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	t.Logf("identity %+v", session.Identity())

	held := watch(session)
	files, _ := connectorapi.Files(session)
	manager, _ := connectorapi.Manages(session)
	uploads, _ := connectorapi.Uploads(session)

	held.wait(t, "/state", `"IDLE"`)

	const folder = "local/connect test"

	_ = manager.DeleteFolder(t.Context(), folder) // what an earlier run left

	if err = manager.CreateFolder(t.Context(), folder); err != nil {
		t.Fatal(err)
	}

	if err = manager.CreateFolder(t.Context(), folder); !errors.Is(err, connectorapi.ErrFileChangeRefused) {
		t.Fatalf("a folder that exists was made again: %v", err)
	}

	for _, name := range []string{"long.gcode", "short.gcode", "Blümchen #1 (50%) [2]+x.gcode"} {
		content := gcode(40)
		if name == "long.gcode" {
			content = gcode(4000)
		}

		var last connectorapi.Progress

		err = uploads.Send(t.Context(), connectorapi.Upload{
			Path: folder + "/" + name, Content: content, Progress: func(p connectorapi.Progress) { last = p },
		})
		if err != nil {
			t.Fatalf("send %q: %v", name, err)
		}

		if last.Sent != content.Size() {
			t.Errorf("%q: the last report says %+v", name, last)
		}

		listing, listErr := files.List(t.Context(), folder+"/"+name)
		if listErr != nil || listing.Directory.Size != content.Size() || listing.Directory.Folder {
			t.Fatalf("list %q: %+v, %v", name, listing, listErr)
		}
	}

	err = uploads.Send(t.Context(), connectorapi.Upload{Path: folder + "/short.gcode", Content: gcode(1)})
	if !errors.Is(err, connectorapi.ErrTransferRefused) || !strings.Contains(fmt.Sprintf("%+v", params(err)), "FILE_EXISTS") {
		t.Fatalf("a file that exists was overwritten: %v", err)
	}

	listing, err := files.List(t.Context(), folder)
	if err != nil || len(listing.Entries) != 3 {
		t.Fatalf("the folder lists %+v, %v", listing, err)
	}

	do(t, session, "core.command.set_nozzle_temperature", map[string]string{"nozzle_temperature": "50"})
	do(t, session, "core.command.set_bed_temperature", map[string]string{"bed_temperature": "40"})
	held.wait(t, "/tools/0/nozzle_target_temp", "50")
	held.wait(t, "/temperature/bed_target", "40")

	do(t, session, "core.command.start_print", map[string]string{"path": "/" + folder + "/long.gcode"})
	held.wait(t, "/state", `"PRINTING"`)

	first := held.get("/job/id")

	do(t, session, "core.command.pause_print", nil)
	held.wait(t, "/state", `"PAUSED"`)
	time.Sleep(3 * time.Second)
	do(t, session, "core.command.resume_print", nil)
	held.wait(t, "/state", `"PRINTING"`)

	// The connection drops during the print. It is still the same print.
	if err = session.Close(); err != nil {
		t.Fatal(err)
	}

	if session, err = built.Connect(t.Context(), endpoint, built.Baseline()); err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	held = watch(session)
	held.wait(t, "/state", `"PRINTING"`)

	if held.get("/job/id") != first {
		t.Errorf("one print has the ids %s and %s", first, held.get("/job/id"))
	}

	manager, _ = connectorapi.Manages(session)
	if err = manager.DeleteFile(t.Context(), folder+"/long.gcode"); !errors.Is(err, connectorapi.ErrFileChangeRefused) {
		t.Errorf("the file that prints was deleted: %v", err)
	}

	do(t, session, "core.command.stop_print", nil)
	held.wait(t, "/state", `"STOPPED"`)
	held.wait(t, "/job/outcome", `"cancelled"`)

	do(t, session, "core.command.start_print", map[string]string{"path": folder + "/Blümchen #1 (50%) [2]+x.gcode"})
	held.wait(t, "/state", `"FINISHED"`)
	held.wait(t, "/job/outcome", `"finished"`)
	held.wait(t, "/job/progress", "100")

	if held.get("/job/id") == first {
		t.Error("two prints have one id")
	}

	held.mu.Lock()
	t.Log("states ", held.states)
	encoded, _ := json.MarshalIndent(held.values, "", " ")
	t.Log(string(encoded))
	held.mu.Unlock()

	if err = manager.DeleteFile(t.Context(), folder); !errors.Is(err, connectorapi.ErrFileChangeRefused) {
		t.Errorf("a folder was deleted as a file: %v", err)
	}

	if err = manager.DeleteFolder(t.Context(), folder); err != nil {
		t.Fatal(err)
	}

	if _, err = files.List(t.Context(), folder); !errors.Is(err, connectorapi.ErrNothingAtPath) {
		t.Errorf("the folder is gone and the listing says %v", err)
	}

	if !slices.Contains(held.states, `"PRINTING"`) {
		t.Error("the second print was never seen as printing")
	}
}

// A file whose bytes stop arriving leaves nothing behind.
func TestLiveBrokenUpload(t *testing.T) {
	built, endpoint := live(t)

	session, err := built.Connect(t.Context(), endpoint, built.Baseline())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	uploads, _ := connectorapi.Uploads(session)
	files, _ := connectorapi.Files(session)

	err = uploads.Send(t.Context(), connectorapi.Upload{Path: "local/broken.gcode", Content: broken{gcode(2000)}})
	if !errors.Is(err, connectorapi.ErrTransferFailed) {
		t.Fatalf("the transfer ended with %v", err)
	}

	if _, err = files.List(t.Context(), "local/broken.gcode"); !errors.Is(err, connectorapi.ErrNothingAtPath) {
		t.Fatalf("something is left: %v", err)
	}

	err = uploads.Send(t.Context(), connectorapi.Upload{Path: "local/model.xyz", Content: gcode(1)})
	if !errors.Is(err, connectorapi.ErrTransferRefused) {
		t.Fatalf("a file OctoPrint cannot print ended with %v", err)
	}
}

// broken is a file that ends in an error half way.
type broken struct{ text }

func (f broken) Open(context.Context, int64) (io.ReadCloser, error) {
	half := io.LimitReader(bytes.NewReader(f.text), f.Size()/2)

	return io.NopCloser(io.MultiReader(half, failing{})), nil
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("the disk is gone") }

// The machine moves in this test. It needs the virtual printer, or free axes.
func TestLiveMoves(t *testing.T) {
	built, endpoint := live(t)

	session, err := built.Connect(t.Context(), endpoint, built.Baseline())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	do(t, session, "core.command.home", nil)
	do(t, session, "core.command.move", map[string]string{"feedrate": "3000", "x": "10", "y": "0.1"})
	do(t, session, "core.command.move_z", map[string]string{"feedrate": "600", "distance": "10"})
	do(t, session, "core.command.move_e", map[string]string{"feedrate": "300", "length": "1"})
	do(t, session, "core.command.send_gcode", map[string]string{"gcode": "M117 Hello"})
	do(t, session, "core.command.disable_steppers", nil)
}

// It prints the largest file on the SD card, and deletes nothing.
func TestLiveCard(t *testing.T) {
	built, endpoint := live(t)

	session, err := built.Connect(t.Context(), endpoint, built.Baseline())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	files, _ := connectorapi.Files(session)

	listing, err := files.List(t.Context(), "sdcard")
	if err != nil {
		t.Skipf("there is no card: %v", err)
	}

	t.Logf("the card holds %+v", listing.Entries)

	if len(listing.Entries) == 0 {
		t.Skip("there is nothing on the card to print")
	}

	largest := slices.MaxFunc(listing.Entries, func(a, b connectorapi.File) int { return int(a.Size - b.Size) })
	held := watch(session)

	do(t, session, "core.command.start_print", map[string]string{"path": "/" + largest.Path})
	held.wait(t, "/state", `"PRINTING"`)
	held.wait(t, "/job/path", `"/`+largest.Path+`"`)
	do(t, session, "core.command.pause_print", nil)
	time.Sleep(5 * time.Second)

	if state := held.get("/state"); state != `"PAUSED"` {
		t.Errorf("the pause ended as %s\n%v", state, held.states)
	}

	do(t, session, "core.command.resume_print", nil)
	held.wait(t, "/state", `"FINISHED"`)
	held.wait(t, "/job/outcome", `"finished"`)
}
