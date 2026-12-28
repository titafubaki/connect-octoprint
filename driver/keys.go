package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// An OctoPrint can be asked for a key of its own: its window shows the question,
// somebody who is signed in there presses Allow, and it hands the key out. The
// plugin behind this is Application Keys, which every OctoPrint brings along.

// ErrWaiting reports an OctoPrint that was asked for a key and whose question
// nobody answered yet.
var ErrWaiting = errors.New("octoprint: waiting for somebody to press Allow in OctoPrint")

// appName is what the question calls this server.
const appName = "Prusa Connect"

const (
	// askEvery is how often the answer is looked for. OctoPrint takes the
	// question back when nobody looks for five seconds.
	askEvery = time.Second
	// askFor is how long OctoPrint keeps the question open, and some more.
	askFor = 11 * time.Minute
	// connectPatience is how long one attempt to connect waits for the answer.
	// The server ends an attempt after 30 seconds, and connecting takes a few.
	connectPatience = 22 * time.Second
)

// KeyState says how it stands with the key of one printer.
type KeyState string

// The states of a key.
const (
	// KeyNone is a printer OctoPrint gave no key for.
	KeyNone KeyState = "none"
	// KeyWaiting is a question nobody answered yet.
	KeyWaiting KeyState = "waiting"
	// KeyRefused is a question somebody declined or nobody answered in time.
	KeyRefused KeyState = "refused"
	// KeyFailed is a question OctoPrint did not take.
	KeyFailed KeyState = "failed"
	// KeyHeld is a printer whose key OctoPrint gave.
	KeyHeld KeyState = "held"
)

// keyring holds the keys OctoPrints gave, by the unit_uid of the endpoint, and
// the questions that are open.
type keyring struct {
	log *slog.Logger
	// file is where the keys are kept, and empty for a driver without a
	// directory, which forgets them when it ends.
	file string

	mu   sync.Mutex
	held map[string]string
	// bases is where each printer was last dialled.
	bases map[string]string
	open  map[string]*asked
}

// asked is one question to an OctoPrint.
type asked struct {
	// started says that a goroutine is on it. A question for a printer that was
	// not dialled yet starts when it is.
	started bool
	state   KeyState
	cancel  context.CancelFunc
	done    chan struct{}
}

func openKeyring(directory string, log *slog.Logger) (*keyring, error) {
	ring := &keyring{
		log: log, held: map[string]string{}, bases: map[string]string{}, open: map[string]*asked{},
	}

	if directory == "" {
		return ring, nil
	}

	ring.file = filepath.Join(directory, "keys.json")

	raw, err := os.ReadFile(ring.file)
	if errors.Is(err, os.ErrNotExist) {
		return ring, nil
	}

	if err != nil {
		return nil, fmt.Errorf("octoprint: read the keys: %w", err)
	}

	if err = json.Unmarshal(raw, &ring.held); err != nil || ring.held == nil {
		// Asking again repairs it, so it is no reason not to start.
		log.Warn("the stored keys cannot be read, and OctoPrint has to be asked again", "error", err)

		ring.held = map[string]string{}
	}

	return ring, nil
}

// saveLocked writes the keys to a new file and puts it in place of the old one,
// so a crash leaves one of the two.
func (k *keyring) saveLocked() error {
	if k.file == "" {
		return nil
	}

	raw, err := json.Marshal(k.held)
	if err != nil {
		return fmt.Errorf("octoprint: render the keys: %w", err)
	}

	// CreateTemp makes a file only this user may read.
	next, err := os.CreateTemp(filepath.Dir(k.file), "keys-*.tmp")
	if err != nil {
		return fmt.Errorf("octoprint: store the keys: %w", err)
	}
	defer os.Remove(next.Name())

	_, err = next.Write(raw)
	if err = errors.Join(err, next.Close()); err != nil {
		return fmt.Errorf("octoprint: store the keys: %w", err)
	}

	if err = os.Rename(next.Name(), k.file); err != nil {
		return fmt.Errorf("octoprint: store the keys: %w", err)
	}

	return nil
}

// ask puts the question for one printer, or leaves the open one as it is.
func (k *keyring) ask(unit string) {
	k.mu.Lock()
	defer k.mu.Unlock()

	if one := k.open[unit]; one != nil && one.state == KeyWaiting {
		return
	}

	k.open[unit] = &asked{state: KeyWaiting, cancel: func() {}, done: make(chan struct{})}
	k.startLocked(unit)
}

// dialled notes where a printer is, and starts a question that waited for it.
func (k *keyring) dialled(unit string, base *url.URL) {
	if unit == "" {
		return
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	k.bases[unit] = base.String()
	k.startLocked(unit)
}

func (k *keyring) startLocked(unit string) {
	one, base := k.open[unit], k.bases[unit]
	if one == nil || one.started || one.state != KeyWaiting || base == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), askFor)
	one.started, one.cancel = true, cancel

	go func() {
		defer cancel()

		key, state, err := askOctoPrint(ctx, base)

		k.mu.Lock()
		defer k.mu.Unlock()
		defer close(one.done)

		// Forgotten while it was open: what came of it is nobody's any more.
		if k.open[unit] != one {
			return
		}

		one.state = state

		if state != KeyHeld {
			k.log.Warn("OctoPrint gave no key", "address", base, "state", string(state), "error", errorText(err))

			return
		}

		delete(k.open, unit)

		k.held[unit] = key
		if err = k.saveLocked(); err != nil {
			k.log.Error("the key works until this extension restarts, and then OctoPrint has to be asked again",
				"address", base, "error", err.Error())
		}

		k.log.Info("OctoPrint gave a key", "address", base)
	}()
}

func errorText(err error) string {
	if err == nil {
		return "somebody declined, or nobody answered in time"
	}

	return err.Error()
}

// await is the key of one printer. While its question is open it waits for the
// answer, for as long as one attempt to connect may take.
func (k *keyring) await(ctx context.Context, unit string) (string, error) {
	k.mu.Lock()
	one := k.open[unit]
	k.mu.Unlock()

	if one != nil && one.stateIn(k) == KeyWaiting {
		patience := time.NewTimer(connectPatience)
		defer patience.Stop()

		select {
		case <-one.done:
		case <-patience.C:
			return "", ErrWaiting
		case <-ctx.Done():
			return "", ErrWaiting
		}
	}

	k.mu.Lock()
	defer k.mu.Unlock()

	return k.held[unit], nil
}

func (a *asked) stateIn(k *keyring) KeyState {
	k.mu.Lock()
	defer k.mu.Unlock()

	return a.state
}

// forget drops the key of one printer and takes an open question back.
func (k *keyring) forget(unit string) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if one := k.open[unit]; one != nil {
		one.cancel()
		delete(k.open, unit)

		if !one.started {
			close(one.done)
		}
	}

	if _, ok := k.held[unit]; !ok {
		return nil
	}

	delete(k.held, unit)

	return k.saveLocked()
}

// states are the printers a key was asked for or given. No key is in it.
func (k *keyring) states() map[string]KeyState {
	k.mu.Lock()
	defer k.mu.Unlock()

	states := map[string]KeyState{}
	for unit := range k.held {
		states[unit] = KeyHeld
	}

	for unit, one := range k.open {
		states[unit] = one.state
	}

	return states
}

// askOctoPrint asks one OctoPrint for a key and follows the question until it is
// answered.
func askOctoPrint(ctx context.Context, address string) (string, KeyState, error) {
	base, err := parseAddress(address)
	if err != nil {
		return "", KeyFailed, err
	}

	api := newClient(base, "", lookTimeout)
	requests := base.JoinPath("plugin", "appkeys", "request")

	var question struct {
		Token string `json:"app_token"`
	}

	err = api.call(ctx, http.MethodPost, requests.String(), map[string]string{"app": appName}, &question)
	switch {
	case refusedWith(err, http.StatusTooManyRequests):
		return "", KeyFailed, fmt.Errorf("it was asked too often, so try again in an hour: %w", err)
	case refusedWith(err, http.StatusNotFound):
		return "", KeyFailed, fmt.Errorf("its plugin Application Keys is off: %w", err)
	case err != nil:
		return "", KeyFailed, err
	case question.Token == "":
		return "", KeyFailed, fmt.Errorf("%w: it did not take the question", ErrUnreachable)
	}

	look := time.NewTicker(askEvery)
	defer look.Stop()

	for {
		select {
		case <-ctx.Done():
			return "", KeyRefused, nil
		case <-look.C:
		}

		var answer struct {
			Key string `json:"api_key"`
		}

		err = api.call(ctx, http.MethodGet, requests.JoinPath(question.Token).String(), nil, &answer)

		switch {
		case refusedWith(err, http.StatusNotFound):
			return "", KeyRefused, nil
		case err == nil && answer.Key != "":
			return answer.Key, KeyHeld, nil
		}
		// Anything else is an open question, or an answer that got lost.
	}
}
