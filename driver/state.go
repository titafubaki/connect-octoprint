package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
)

// The state paths that connectorapi has no constant for. Prusa printers report
// at the same ones.
const (
	statePath     = "/state"
	bedPath       = "/temperature/bed"
	bedTargetPath = "/temperature/bed_target"
)

// machineReading is one reading of the machine.
type machineReading struct {
	printer printerReply
	// operational is whether OctoPrint has a working connection to the printer.
	// Without one there are no flags and no temperatures.
	operational bool
	job         jobReply
}

type printerReply struct {
	Temperature map[string]*heater `json:"temperature"`
	State       struct {
		Flags struct {
			Printing bool `json:"printing"`
			Paused   bool `json:"paused"`
			// Pausing, Resuming, Cancelling and Finishing are the moves between
			// two states. The print is still on the bed in all four.
			Pausing    bool `json:"pausing"`
			Resuming   bool `json:"resuming"`
			Cancelling bool `json:"cancelling"`
			Finishing  bool `json:"finishing"`
			Error      bool `json:"error"`
			Ready      bool `json:"ready"`
			// SDReady is whether a card is in the printer.
			SDReady bool `json:"sdReady"`
		} `json:"flags"`
	} `json:"state"`
}

type heater struct {
	Actual *float64 `json:"actual"`
	Target *float64 `json:"target"`
}

type jobReply struct {
	Job struct {
		File struct {
			Path    string `json:"path"`
			Display string `json:"display"`
			Origin  string `json:"origin"`
			Size    *int64 `json:"size"`
		} `json:"file"`
	} `json:"job"`
	Progress struct {
		Completion    *float64 `json:"completion"`
		PrintTime     *float64 `json:"printTime"`
		PrintTimeLeft *float64 `json:"printTimeLeft"`
	} `json:"progress"`
	State string `json:"state"`
	// Error is why the last connection to the printer ended, where it was not
	// somebody who ended it. OctoPrint 2 says it only here.
	Error string `json:"error"`
}

// readMachine asks for the printer and the job. OctoPrint answers the first
// with 409 while no printer is connected to it, which is a reading too.
func readMachine(ctx context.Context, api *client) (machineReading, error) {
	reading := machineReading{operational: true}

	if err := api.get(ctx, &reading.printer, "printer"); err != nil {
		if !refusedWith(err, http.StatusConflict) {
			return reading, err
		}

		reading.operational = false
	}

	return reading, api.get(ctx, &reading.job, "job")
}

// state is the machine's own state, before the job tracker says how the last
// print ended.
func (r machineReading) state() connectorapi.StateName {
	if !r.operational {
		// The text is all OctoPrint says here. The words are the ones of
		// octoprint.util.comm and of octoprint.printer.connection.
		switch text := r.job.State; {
		case strings.HasPrefix(text, "Error"):
			return stateError
		case strings.HasPrefix(text, "Offline"), text == "":
			return stateOffline
		default: // Opening serial connection, Detecting, Connecting
			return stateBusy
		}
	}

	switch flags := r.printer.State.Flags; {
	case flags.Error:
		return stateError
	case flags.Paused, flags.Pausing:
		return statePaused
	case flags.Printing, flags.Resuming, flags.Cancelling, flags.Finishing:
		return statePrinting
	case flags.Ready:
		return stateIdle
	default: // operational and not ready, such as a transfer to the SD card
		return stateBusy
	}
}

// failed is whether OctoPrint lost its printer or could not reach it. Without an
// error somebody took the printer off, or nobody ever connected it.
func (r machineReading) failed() bool {
	return !r.operational && r.state() != stateBusy && (r.job.Error != "" || strings.Contains(strings.ToLower(r.job.State), "error"))
}

// path is the file of the job, on the storage OctoPrint keeps it on.
func (r machineReading) path() string {
	file := r.job.Job.File
	if file.Path == "" {
		return ""
	}

	return "/" + storageOf(file.Origin) + "/" + strings.TrimPrefix(file.Path, "/")
}

// jobTracker gives each print an id, because OctoPrint counts none, and
// remembers how the last one ended, because OctoPrint is "Operational" again
// right after it.
type jobTracker struct {
	mu sync.Mutex
	id string
	// last is the id of the print before, which the next one must not get.
	last      string
	path      string
	printTime float64
	// ended is the state shown after a print, until the next one starts or the
	// printer goes away.
	ended connectorapi.StateName
}

// read turns one reading into patches. The state comes first, because the
// server opens a print only for an id that arrives while the state says that
// something prints.
func (t *jobTracker) read(r machineReading, now time.Time) patches {
	t.mu.Lock()
	defer t.mu.Unlock()

	var out patches

	state := r.state()

	switch {
	case state == statePrinting || state == statePaused:
		t.follow(r, now)
		out.set(statePath, state)
		out.set(connectorapi.JobIDPath, t.id)
		out.remove(connectorapi.JobOutcomePath)
		out.job(r)
	case t.id != "":
		// The last progress and the outcome go out before the state that closes
		// the record on the server. Another file may be selected by now, and its
		// name does not belong to this print.
		if r.path() == t.path {
			out.job(r)
		}

		out.set(connectorapi.JobOutcomePath, t.end(r, state))

		if t.ended != "" {
			state = t.ended
		}

		out.set(statePath, state)
	case state == stateIdle && t.ended != "":
		out.set(statePath, t.ended)
	default:
		t.ended = ""
		out.set(statePath, state)
	}

	return out
}

// follow keeps the id of the running print, or makes one for a new print: a
// different file, or the same file with a print time that went back.
func (t *jobTracker) follow(r machineReading, now time.Time) {
	path, elapsed := r.path(), t.printTime
	if r.job.Progress.PrintTime != nil {
		elapsed = *r.job.Progress.PrintTime
	}

	if t.id == "" || path != t.path || elapsed < t.printTime {
		if r.job.Progress.PrintTime == nil {
			elapsed = 0
		}

		started := now.Add(-time.Duration(elapsed * float64(time.Second)))
		t.id, t.path, t.ended = jobID(path, started), path, ""

		// The same file again within a minute.
		if t.id == t.last {
			t.id = jobID(path+"\x00"+t.last, started)
		}

		t.last = t.id
	}

	t.printTime = elapsed
}

// end closes the print and says how it ended.
func (t *jobTracker) end(r machineReading, state connectorapi.StateName) connectorapi.JobOutcome {
	t.id, t.path, t.printTime, t.ended = "", "", 0, ""

	completion := r.job.Progress.Completion

	switch {
	case completion != nil && *completion >= 100:
		if state == stateIdle {
			t.ended = stateFinished
		}

		return connectorapi.JobFinished
	case state == stateIdle || state == stateBusy:
		t.ended = stateStopped

		return connectorapi.JobCancelled
	default: // the printer reported an error, or its connection went away
		return connectorapi.JobFailed
	}
}

// jobID derives an id from the file and the minute the print began. The minute
// is coarse so that a restart of this module during a print finds the same id
// again.
func jobID(path string, started time.Time) string {
	const idBytes = 16

	sum := sha256.Sum256([]byte(path + "\x00" + started.UTC().Truncate(time.Minute).Format(time.RFC3339)))

	return hex.EncodeToString(sum[:idBytes])
}

// patches collects the state patches of one reading.
type patches []connectorapi.StatePatch

func (p *patches) set(path string, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return
	}

	*p = append(*p, connectorapi.StatePatch{Path: path, Value: encoded})
}

func (p *patches) remove(path string) {
	*p = append(*p, connectorapi.StatePatch{Path: path, Value: json.RawMessage("null")})
}

// number writes a reading, and nothing for one the machine did not give.
func (p *patches) number(path string, value *float64) {
	if value != nil {
		p.set(path, math.Round(*value*10)/10)
	}
}

// job writes the file and the progress of the running print.
func (p *patches) job(r machineReading) {
	path := r.path()
	if path == "" {
		return
	}

	file, progress := r.job.Job.File, r.job.Progress

	p.set(connectorapi.JobPathPath, path)

	if file.Display != "" {
		p.set(connectorapi.JobDisplayPath, file.Display)
	}

	if file.Size != nil {
		p.set(connectorapi.JobSizePath, *file.Size)
	} else {
		p.remove(connectorapi.JobSizePath)
	}

	if progress.Completion != nil {
		p.set(connectorapi.JobProgressPath, int(*progress.Completion))
	}

	if progress.PrintTime != nil {
		p.set(connectorapi.JobTimePrintingPath, int(*progress.PrintTime))
	}

	if progress.PrintTimeLeft != nil {
		p.set(connectorapi.JobTimeRemainingPath, int(*progress.PrintTimeLeft))
	} else {
		p.remove(connectorapi.JobTimeRemainingPath)
	}
}

// temperatures writes the bed and every hotend. While no printer is connected
// there are none, and an old reading must not stand there as if it were new.
func (p *patches) temperatures(r machineReading, heads int) {
	if !r.operational {
		p.remove(bedPath)
		p.remove(bedTargetPath)

		for head := range heads {
			p.remove(connectorapi.ToolPath(connectorapi.HeadID(head), connectorapi.NozzleTemp))
			p.remove(connectorapi.ToolPath(connectorapi.HeadID(head), connectorapi.NozzleTargetTemp))
		}

		return
	}

	if bed := r.printer.Temperature["bed"]; bed != nil {
		p.number(bedPath, bed.Actual)
		p.number(bedTargetPath, bed.Target)
	}

	for head := range heads {
		if tool := r.printer.Temperature["tool"+strconv.Itoa(head)]; tool != nil {
			id := connectorapi.HeadID(head)
			p.number(connectorapi.ToolPath(id, connectorapi.NozzleTemp), tool.Actual)
			p.number(connectorapi.ToolPath(id, connectorapi.NozzleTargetTemp), tool.Target)
		}
	}
}

// profile writes what the printer profile says: the heads and their nozzle.
func (p *patches) profile(machine printerProfile) {
	heads := machine.heads()
	p.set(connectorapi.ToolCountPath, heads)

	for head := range heads {
		id := connectorapi.HeadID(head)
		p.set(connectorapi.ToolPath(id, connectorapi.ToolEnabled), true)
		p.set(connectorapi.ToolPath(id, connectorapi.ToolType), connectorapi.ToolTypeHead)

		// OctoPrint does not say which of several heads is picked.
		if heads == 1 {
			p.set(connectorapi.ToolPath(id, connectorapi.ToolActive), true)
		}

		if diameter := machine.Extruder.NozzleDiameter; diameter > 0 {
			p.set(connectorapi.ToolPath(id, connectorapi.FeatureNozzleDiameter), diameter)
		}
	}

	// The space a print may fill stays out on purpose. With it the web app draws
	// a plate that moves the head only from a position the printer reports, and
	// OctoPrint reports none. Without it the app draws arrow buttons, which work.
	// The null takes back what version 0.1.0 reported.
	p.remove(connectorapi.BuildVolumeXPath)
	p.remove(connectorapi.BuildVolumeYPath)
	p.remove(connectorapi.BuildVolumeZPath)
}
