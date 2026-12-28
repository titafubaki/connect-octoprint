// Package driver is the OctoPrint dialect of Prusa Connect. The server dials an
// OctoPrint at the address of an endpoint, and this package reads the printer's
// state from its REST API and turns commands into REST calls.
//
// Nothing is installed on the OctoPrint side. It is asked for an API key, and
// somebody who is signed in there allows it.
//
// The endpoint options say what OctoPrint does not know about the machine:
//
//	model     the printer's model. Empty takes the model of OctoPrint's
//	          printer profile
//	vendor    who made it. Empty reports "OctoPrint"
//	serial    the serial number. Empty reports none
//	unit_uid  the stable identity. Empty derives one from the address, so set
//	          it where the address can change
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
)

// Settings are what an operator sets on the module's Settings tab.
type Settings struct {
	// AutoConnect lets OctoPrint connect to its printer when that is switched on.
	// Nothing set means that it does.
	AutoConnect *bool `json:"auto_connect"`
	// PollInterval is how often the state is read.
	PollInterval string `json:"poll_interval"`
	// Timeout bounds one call to OctoPrint. An upload is not bounded by it.
	Timeout string `json:"timeout"`
	// Directory is where the keys OctoPrints gave are kept. The server names it,
	// and it is no setting. Empty forgets them when the driver ends.
	Directory string `json:"-"`
}

// The defaults, which module.yaml repeats, and the shortest interval. A Pi Zero
// answers a request in some hundred milliseconds.
const (
	defaultPollInterval = 2 * time.Second
	defaultTimeout      = 10 * time.Second
	minPollInterval     = 500 * time.Millisecond
)

// ErrSettings reports a setting this driver cannot use.
var ErrSettings = errors.New("octoprint: invalid setting")

// Driver dials OctoPrint servers.
type Driver struct {
	auto    bool
	poll    time.Duration
	timeout time.Duration
	log     *slog.Logger
	keys    *keyring

	// sockets opens the ways a search asks the network. A test puts its own in.
	sockets   func() []socket
	searching sync.Mutex

	// jobs keeps the print of each machine across sessions, so a connection
	// that drops during a print does not make a second print of it.
	mu   sync.Mutex
	jobs map[string]*jobTracker
	// links keeps what is known about each OctoPrint and its printer, for the same
	// reason, and sessions are the ones that run. Both go by the identity.
	links    map[string]*link
	sessions map[string]*Session
	// failing is why the last dial of an address failed, empty once it works.
	failing map[string]string
	// dialled are the OctoPrints this driver was told to connect to.
	dialled map[string]bool
}

var _ connectorapi.Outbound = (*Driver)(nil)

// New builds the driver from the settings of the module.
func New(settings Settings, log *slog.Logger) (*Driver, error) {
	poll, err := duration("poll_interval", settings.PollInterval, defaultPollInterval)
	if err != nil {
		return nil, err
	}

	if poll < minPollInterval {
		return nil, fmt.Errorf("%w: poll_interval is %s, and the shortest is %s", ErrSettings, poll, minPollInterval)
	}

	timeout, err := duration("timeout", settings.Timeout, defaultTimeout)
	if err != nil {
		return nil, err
	}

	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	keys, err := openKeyring(settings.Directory, log)
	if err != nil {
		return nil, err
	}

	return &Driver{
		auto: settings.AutoConnect == nil || *settings.AutoConnect, poll: poll, timeout: timeout, log: log,
		keys: keys, sockets: networkSockets, links: map[string]*link{}, sessions: map[string]*Session{},
		jobs: map[string]*jobTracker{}, failing: map[string]string{}, dialled: map[string]bool{},
	}, nil
}

func duration(key, text string, fallback time.Duration) (time.Duration, error) {
	if text == "" {
		return fallback, nil
	}

	parsed, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %w", ErrSettings, key, err)
	}

	if parsed <= 0 {
		return 0, fmt.Errorf("%w: %s must be more than zero", ErrSettings, key)
	}

	return parsed, nil
}

// Baseline is everything this driver can do for any OctoPrint.
func (d *Driver) Baseline() connectorapi.Set { return baseline() }

// Connect reads what the machine is and starts to poll it.
func (d *Driver) Connect(
	ctx context.Context, endpoint connectorapi.Endpoint, profile connectorapi.Set,
) (connectorapi.Session, error) {
	session, err := d.connect(ctx, endpoint, profile)
	if err != nil {
		// The host logs a failed dial in its own log. This line is the one a
		// person finds on the module's log tab.
		if d.isNews(endpoint.Address, err.Error()) {
			d.log.WarnContext(ctx, "cannot connect to OctoPrint, and keeps trying",
				"address", endpoint.Address, "error", err.Error())
		}

		return nil, err
	}

	d.isNews(endpoint.Address, "")

	d.log.InfoContext(ctx, "connected to OctoPrint",
		"address", endpoint.Address, "version", session.identity.Firmware.String())

	return session, nil
}

// isNews keeps what the last dial of an address ended with, and reports whether
// this one ended another way. The host dials a printer that is switched off
// once a minute, and one line about it is enough.
func (d *Driver) isNews(address, ending string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.failing[address] == ending {
		return false
	}

	d.failing[address] = ending

	return true
}

func (d *Driver) connect(
	ctx context.Context, endpoint connectorapi.Endpoint, profile connectorapi.Set,
) (*Session, error) {
	base, err := parseAddress(endpoint.Address)
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	d.dialled[base.String()] = true
	d.mu.Unlock()

	key, err := d.keyOf(ctx, endpoint, base)
	if err != nil {
		return nil, err
	}

	api := newClient(base, key, d.timeout)

	var version versionReply
	if err = api.get(ctx, &version, "version"); err != nil {
		if refusedWith(err, http.StatusForbidden) || refusedWith(err, http.StatusUnauthorized) {
			return nil, fmt.Errorf("%w: %w", ErrKey, err)
		}

		return nil, err
	}

	var profiles profilesReply
	if err = api.get(ctx, &profiles, "printerprofiles"); err != nil {
		return nil, err
	}

	machine := profiles.current()
	identity := identityOf(endpoint, base.Host+base.Path, version, machine)

	first, err := readMachine(ctx, api)
	if err != nil {
		return nil, err
	}

	session := &Session{
		api: api, log: d.log, poll: d.poll, machine: machine, identity: identity,
		caps:       baseline().Intersect(profile).Intersect(probe(machine)),
		jobs:       d.trackerOf(identity.UnitUID),
		link:       d.linkOf(identity.UnitUID),
		cardOrigin: cardOrigin(version),
		patches:    make(chan connectorapi.StatePatch, patchBacklog),
		nudge:      make(chan struct{}, 1),
		done:       make(chan struct{}),
	}

	d.opened(identity.UnitUID, session)
	session.start(first, func() { d.ended(identity.UnitUID, session) })

	return session, nil
}

// keyOf is the key an OctoPrint gave. While its question for one is open, it
// waits for the answer.
func (d *Driver) keyOf(ctx context.Context, endpoint connectorapi.Endpoint, base *url.URL) (string, error) {
	unit := endpoint.Options["unit_uid"]
	d.keys.dialled(unit, base)

	key, err := d.keys.await(ctx, unit)
	if err != nil {
		return "", err
	}

	if key == "" {
		return "", fmt.Errorf("%w: OctoPrint gave none yet. "+
			"Ask it for access on the OctoPrint printers tab, and then press Allow in OctoPrint", ErrKey)
	}

	return key, nil
}

func (d *Driver) trackerOf(unit string) *jobTracker {
	d.mu.Lock()
	defer d.mu.Unlock()

	tracker, ok := d.jobs[unit]
	if !ok {
		tracker = &jobTracker{}
		d.jobs[unit] = tracker
	}

	return tracker
}

// defaultVendor is the vendor of a machine whose endpoint names none.
const defaultVendor = "OctoPrint"

// identityOf builds the identity from the endpoint options and falls back to
// what OctoPrint says.
func identityOf(
	endpoint connectorapi.Endpoint, location string, version versionReply, machine printerProfile,
) connectorapi.Identity {
	option := func(key, fallback string) string {
		if value := endpoint.Options[key]; value != "" {
			return value
		}

		return fallback
	}

	model := machine.Model
	vendor := defaultVendor

	if known, maker, ok := knownModel(model); ok {
		model, vendor = known, maker
	} else if model == "" || model == genericModel {
		model = modelOctoPrint
	}

	return connectorapi.Identity{
		Vendor: option("vendor", vendor),
		Model:  option("model", model),
		// OctoPrint does not report the printer's firmware, so this names the
		// software the server really talks to.
		Firmware: connectorapi.NewFirmwareLabel(version.Text),
		Serial:   option("serial", ""),
		UnitUID:  option("unit_uid", "octoprint:"+location),
	}
}

// genericModel is the model of the profile a new OctoPrint starts with, which
// says nothing about the machine.
const genericModel = "Generic RepRap Printer"

type versionReply struct {
	Server string `json:"server"`
	Text   string `json:"text"`
}

type profilesReply struct {
	Profiles map[string]printerProfile `json:"profiles"`
}

// printerProfile is the part of an OctoPrint printer profile this driver reads.
type printerProfile struct {
	Model   string `json:"model"`
	Current bool   `json:"current"`
	Default bool   `json:"default"`
	Volume  struct {
		Width  float64 `json:"width"`
		Depth  float64 `json:"depth"`
		Height float64 `json:"height"`
	} `json:"volume"`
	HeatedBed bool `json:"heatedBed"`
	Extruder  struct {
		Count          int     `json:"count"`
		NozzleDiameter float64 `json:"nozzleDiameter"`
		SharedNozzle   bool    `json:"sharedNozzle"`
	} `json:"extruder"`
}

// heads is how many hotends the machine has.
func (p printerProfile) heads() int {
	if p.Extruder.SharedNozzle || p.Extruder.Count < 1 {
		return 1
	}

	return p.Extruder.Count
}

// current is the profile in use, or the default one while no printer is
// connected.
func (r profilesReply) current() printerProfile {
	var fallback printerProfile

	for _, profile := range r.Profiles {
		if profile.Current {
			return profile
		}

		if profile.Default {
			fallback = profile
		}
	}

	return fallback
}

// DecodeSettings reads the settings the host sends.
func DecodeSettings(raw json.RawMessage) (Settings, error) {
	var settings Settings
	if len(raw) == 0 {
		return settings, nil
	}

	if err := json.Unmarshal(raw, &settings); err != nil {
		return settings, fmt.Errorf("%w: %w", ErrSettings, err)
	}

	return settings, nil
}
