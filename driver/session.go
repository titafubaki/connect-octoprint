package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
	"github.com/prusa3d/prusa-connect/sdk/fault"
)

const (
	// patchBacklog bounds how many patches wait for the host. One reading is
	// about thirty.
	patchBacklog = 256
	// failuresToEnd is how many readings in a row may fail before the session
	// ends. The server then shows the printer as not reporting and dials again.
	failuresToEnd = 3
	// freeEvery is how often the free space is read when nothing changed it from
	// here. It costs a listing, so it is not part of every reading.
	freeEvery = time.Minute
)

// Session is one OctoPrint and the printer behind it. One goroutine reads the
// state, and it is the only one that writes to patches and closes it.
type Session struct {
	api      *client
	log      *slog.Logger
	poll     time.Duration
	machine  printerProfile
	identity connectorapi.Identity
	caps     connectorapi.Set
	jobs     *jobTracker
	link     *link

	patches chan connectorapi.StatePatch
	// nudge asks for a reading now, after a command changed something.
	nudge chan struct{}

	closing sync.Once
	done    chan struct{}

	// free is the room on the storage, nil while it is not known. freeStale asks
	// the next reading to read it again.
	free      atomic.Pointer[int64]
	freeStale atomic.Bool

	// cardOrigin is OctoPrint's name for the SD card. cardReady is whether one is
	// in the printer, idle whether the printer has nothing to do, and cardRead
	// when a listing last asked the printer, in nanoseconds.
	cardOrigin string
	cardReady  atomic.Bool
	idle       atomic.Bool
	cardRead   atomic.Int64
	// fromCard is whether the file of the job is on the card, and pauses counts
	// what was done to the print from here.
	fromCard atomic.Bool
	pauses   atomic.Uint64

	sending atomic.Bool
	dropped atomic.Uint64
	refused atomic.Uint64
}

var (
	_ connectorapi.Session      = (*Session)(nil)
	_ connectorapi.ReportsProbe = (*Session)(nil)
	_ connectorapi.CountsLink   = (*Session)(nil)
	_ connectorapi.Filesystem   = (*Session)(nil)
	_ connectorapi.FileManager  = (*Session)(nil)
	_ connectorapi.Transfers    = (*Session)(nil)
)

// Identity is what the machine is called.
func (s *Session) Identity() connectorapi.Identity { return s.identity }

// Capabilities is the resolved set. It does not change within a session.
func (s *Session) Capabilities() (connectorapi.Set, uint64) { return s.caps.Clone(), 1 }

// Probe is the same set. A server reads it to offer no command the printer
// profile rules out.
func (s *Session) Probe() connectorapi.Set { return s.caps.Clone() }

// State is the channel of the readings.
func (s *Session) State() <-chan connectorapi.StatePatch { return s.patches }

// Dropped is how many patches the host was too slow to read.
func (s *Session) Dropped() uint64 { return s.dropped.Load() }

// Refused is how many readings failed.
func (s *Session) Refused() uint64 { return s.refused.Load() }

// Close ends the session. The reader closes the channel.
func (s *Session) Close() error {
	s.closing.Do(func() { close(s.done) })

	return nil
}

// start begins to read. ended is called when the session is over.
func (s *Session) start(first machineReading, ended func()) {
	s.note(first)

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		<-s.done
		cancel()
	}()

	go func() {
		defer ended()
		defer close(s.patches)
		defer func() { _ = s.Close() }() // it only closes a channel

		s.read(ctx, first)
	}()
}

// read reports the first reading and then polls until the session is closed or
// OctoPrint stops answering.
func (s *Session) read(ctx context.Context, first machineReading) {
	s.report(first)
	s.follow(ctx, first)

	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()

	failures, freeRead := 0, time.Time{}

	for {
		if s.freeStale.Load() || time.Since(freeRead) >= freeEvery {
			freeRead = time.Now()
			_, _ = s.root(ctx) // the next one may work, and a dead OctoPrint shows below
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.nudge:
		}

		reading, err := readMachine(ctx, s.api)
		if ctx.Err() != nil {
			return
		}

		if err != nil {
			failures++
			s.refused.Add(1)

			if failures >= failuresToEnd {
				s.log.Warn("OctoPrint stopped answering", "address", s.api.base.String(), "error", err.Error())

				return
			}

			continue
		}

		failures = 0

		s.report(reading)
		s.follow(ctx, reading)
	}
}

// report queues everything one reading says. Each reading is complete, so a
// patch that is dropped comes again with the next one.
func (s *Session) report(reading machineReading) {
	s.note(reading)

	out := s.jobs.read(reading, time.Now())
	out.temperatures(reading, s.machine.heads())
	out.profile(s.machine)

	for _, patch := range out {
		s.queue(patch)
	}
}

// note keeps what the file calls need to know.
func (s *Session) note(reading machineReading) {
	s.cardReady.Store(reading.operational && reading.printer.State.Flags.SDReady)
	s.idle.Store(reading.state() == stateIdle)
	s.fromCard.Store(storageOf(reading.job.Job.File.Origin) == cardName)
}

// queue never waits. When the host falls behind, the oldest patch goes.
func (s *Session) queue(patch connectorapi.StatePatch) {
	for {
		select {
		case s.patches <- patch:
			return
		default:
		}

		select {
		case <-s.patches:
			s.dropped.Add(1)
		default:
		}
	}
}

// Do carries out one command.
func (s *Session) Do(ctx context.Context, cmd connectorapi.Command) (connectorapi.Result, error) {
	// The host checks the arguments against what the driver offers for every
	// printer. What this one can do is narrower: its bed ends sooner, and it may
	// have a single nozzle.
	cmd, err := s.caps.Validate(cmd)
	if err != nil {
		return connectorapi.Result{}, err
	}

	// A command its caller has given up on must not move the machine.
	if err = ctx.Err(); err != nil {
		return connectorapi.Result{}, fmt.Errorf("octoprint: %s: %w", cmd.Verb, err)
	}

	select {
	case <-s.done:
		return connectorapi.Result{}, fmt.Errorf("octoprint: %s: the session has ended", cmd.Verb)
	default:
	}

	answer, err := s.carryOut(ctx, cmd)

	if refused, ok := errors.AsType[*refusal](err); ok {
		return connectorapi.Result{MachineReason: refused.Reason}, nil
	}

	if _, coded := errors.AsType[*fault.Fault](err); coded {
		return connectorapi.Result{}, err
	}

	if err != nil {
		return connectorapi.Result{}, connectorapi.CommandUnanswered.
			New("OctoPrint gave no usable answer to the command").
			With(fault.StringParam("verb", cmd.Verb.String())).
			Wrap(err)
	}

	select {
	case s.nudge <- struct{}{}:
	default:
	}

	result := connectorapi.Result{OK: true}

	if answer != nil {
		if result.Raw, err = json.Marshal(answer); err != nil {
			return connectorapi.Result{}, fmt.Errorf("octoprint: %s: encode the answer: %w", cmd.Verb, err)
		}
	}

	return result, nil
}

// carryOut is the REST call of each command. The answer is what a read returns.
func (s *Session) carryOut(ctx context.Context, cmd connectorapi.Command) (any, error) {
	path := cmd.Args["path"]

	switch cmd.Verb {
	case verbStatus:
		return s.status(ctx)
	case verbStart:
		return nil, s.startPrint(ctx, path)
	case verbPause:
		return nil, s.pause(ctx)
	case verbResume:
		s.pauses.Add(1)

		return nil, s.api.post(ctx, map[string]string{"command": "pause", "action": "resume"}, "job")
	case verbStop:
		s.pauses.Add(1)

		return nil, s.api.post(ctx, map[string]string{"command": "cancel"}, "job")
	case verbNozzle:
		return nil, s.heatNozzle(ctx, cmd.Args["tool"], cmd.Args["nozzle_temperature"])
	case verbBed:
		degrees, err := strconv.Atoi(cmd.Args["bed_temperature"])
		if err != nil {
			return nil, fmt.Errorf("octoprint: %s: %w", cmd.Verb, err)
		}

		return nil, s.api.post(ctx, map[string]any{"command": "target", "target": degrees}, "printer", "bed")
	case verbHome:
		return nil, s.home(ctx, cmd.Args["axis"])
	case verbMove:
		return nil, s.jog(ctx, cmd.Args["feedrate"], map[string]string{"x": cmd.Args["x"], "y": cmd.Args["y"]})
	case verbMoveZ:
		return nil, s.jog(ctx, cmd.Args["feedrate"], map[string]string{"z": cmd.Args["distance"]})
	case verbMoveE:
		return nil, s.extrude(ctx, cmd.Args["feedrate"], cmd.Args["length"])
	case verbSteppersOff:
		return nil, s.api.post(ctx, map[string]string{"command": "M84"}, "printer", "command")
	case verbGCode:
		return nil, s.sendGCode(ctx, cmd.Args["gcode"])
	case connectorapi.VerbSendInfo:
		return s.Storages(ctx)
	case connectorapi.VerbSendFileInfo:
		return s.List(ctx, path)
	case connectorapi.VerbCreateFolder:
		return nil, s.CreateFolder(ctx, path)
	case connectorapi.VerbDeleteFile:
		return nil, s.DeleteFile(ctx, path)
	case connectorapi.VerbDeleteFolder:
		return nil, s.DeleteFolder(ctx, path)
	}

	return nil, fmt.Errorf("octoprint: %s has no call", cmd.Verb)
}

func (s *Session) heatNozzle(ctx context.Context, tool, temperature string) error {
	degrees, err := strconv.Atoi(temperature)
	if err != nil {
		return fmt.Errorf("octoprint: nozzle temperature: %w", err)
	}

	if tool == "" {
		tool = "0"
	}

	return s.api.post(ctx, map[string]any{
		"command": "target", "targets": map[string]int{"tool" + tool: degrees},
	}, "printer", "tool")
}
