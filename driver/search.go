package driver

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// searchWindow is how long a search listens. A Pi answers within a second.
	searchWindow = 3 * time.Second
	// searchLimit bounds a search with every look it takes.
	searchLimit = 15 * time.Second
	// lookTimeout bounds one look at an OctoPrint while searching.
	lookTimeout = 3 * time.Second
	// unitLength is how much of a digest names a printer. The printers this
	// server knows from elsewhere have a fingerprint of this length.
	unitLength = 50
)

// Found is an OctoPrint on the network that this driver does not connect to yet.
type Found struct {
	// UnitUID is the identity the printer has once it is added. It comes from
	// the id OctoPrint made for itself, so it stays when the address changes.
	UnitUID string `json:"unit_uid"`
	// Name is what OctoPrint is called: the name set in it, or its host name.
	Name string `json:"name"`
	// Named says that somebody chose the name.
	Named   bool   `json:"named"`
	Address string `json:"address"`
	Version string `json:"version,omitempty"`
	Model   string `json:"model,omitempty"`
	Vendor  string `json:"vendor,omitempty"`
}

// Search looks for OctoPrints on the local network. It answers those that can
// hand out a key and that this driver was not told to connect to.
func (d *Driver) Search(ctx context.Context) []Found {
	// Two searches at once would only double the packets.
	d.searching.Lock()
	defer d.searching.Unlock()

	ctx, cancel := context.WithTimeout(ctx, searchLimit)
	defer cancel()

	services := askNetwork(ctx, d.sockets(), searchWindow)

	d.mu.Lock()
	dialled := make([]string, 0, len(d.dialled))
	for base := range d.dialled {
		dialled = append(dialled, base)
	}
	d.mu.Unlock()

	var (
		looking sync.WaitGroup
		mu      sync.Mutex
		known   = map[string]bool{}
		found   []Found
	)

	// An OctoPrint may have been added under another of its addresses, so the
	// ones in use are asked for their id.
	for _, base := range dialled {
		looking.Go(func() {
			parsed, err := url.Parse(base)
			if err != nil {
				return
			}

			if id := octoprintID(ctx, parsed); id != "" {
				mu.Lock()
				defer mu.Unlock()

				known[unitOf(id)] = true
			}
		})
	}

	for _, one := range services {
		looking.Go(func() {
			if result, ok := d.look(ctx, one); ok {
				mu.Lock()
				defer mu.Unlock()

				found = append(found, result)
			}
		})
	}

	looking.Wait()

	found = slices.DeleteFunc(found, func(one Found) bool { return known[one.UnitUID] })
	slices.SortFunc(found, func(a, b Found) int { return strings.Compare(a.UnitUID, b.UnitUID) })
	found = slices.CompactFunc(found, func(a, b Found) bool { return a.UnitUID == b.UnitUID })
	slices.SortFunc(found, func(a, b Found) int { return strings.Compare(a.Name+a.UnitUID, b.Name+b.UnitUID) })

	return found
}

// look finds the address an announced OctoPrint really answers at.
func (d *Driver) look(ctx context.Context, one service) (Found, bool) {
	id := one.Text["uuid"]
	if id == "" {
		return Found{}, false
	}

	for _, base := range addressesOf(one) {
		if octoprintID(ctx, base) != id {
			continue
		}

		if status, _ := look(ctx, base.JoinPath("plugin", "appkeys", "probe")); status != http.StatusNoContent {
			d.log.WarnContext(ctx, "found an OctoPrint that hands out no keys. "+
				"Turn its plugin Application Keys on",
				"address", base.String())

			return Found{}, false
		}

		name, named := nameOf(one.Instance)
		found := Found{
			UnitUID: unitOf(id), Name: name, Named: named, Address: base.String(), Version: one.Text["version"],
		}

		model, vendor, ok := knownModel(one.Text["model"])
		if !ok && named {
			model, vendor, ok = knownModel(name)
		}

		if ok {
			found.Model, found.Vendor = model, vendor
		}

		return found, true
	}

	d.log.WarnContext(ctx, "an OctoPrint announces itself on the network and does not answer",
		"name", one.Instance, "port", one.Port)

	return Found{}, false
}

// addressesOf are the addresses an announced OctoPrint may answer at. It names
// the port it listens on itself, which a proxy in front of it can hide, as on
// some OctoPi images.
func addressesOf(one service) []*url.URL {
	ports := []uint16{one.Port}

	for _, usual := range []uint16{80, 5000} {
		if usual != one.Port {
			ports = append(ports, usual)
		}
	}

	path := "/" + strings.Trim(one.Text["path"], "/")

	var bases []*url.URL

	for _, address := range one.Addresses {
		for _, port := range ports {
			host := address.String()
			if port != 80 {
				host = net.JoinHostPort(host, strconv.Itoa(int(port)))
			}

			bases = append(bases, &url.URL{Scheme: "http", Host: host, Path: strings.TrimRight(path, "/")})
		}
	}

	return bases
}

// octoprintID is the id an OctoPrint made for itself, and empty where none
// answers. OctoPrint shows it to everybody on the network.
func octoprintID(ctx context.Context, base *url.URL) string {
	status, body := look(ctx, base.JoinPath("plugin", "discovery", "discovery.xml"))
	if status != http.StatusOK {
		return ""
	}

	var described struct {
		UDN string `xml:"device>UDN"`
	}

	if err := xml.Unmarshal(body, &described); err != nil {
		return ""
	}

	return strings.TrimPrefix(strings.TrimSpace(described.UDN), "uuid:")
}

// look reads one address without a key. It answers status 0 when nothing did.
func look(ctx context.Context, target *url.URL) (int, []byte) {
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return 0, nil
	}

	response, err := newClient(target, "", lookTimeout).http.Do(request)
	if err != nil {
		return 0, nil
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxReasonBytes))
	if err != nil {
		return 0, nil
	}

	return response.StatusCode, body
}

// unitOf is the identity of the printer on the OctoPrint with this id.
func unitOf(id string) string {
	digest := sha256.Sum256([]byte("octoprint:" + strings.ToLower(id)))

	return base32.StdEncoding.EncodeToString(digest[:])[:unitLength]
}

var (
	chosenName = regexp.MustCompile(`^OctoPrint instance "(.+)"$`)
	hostName   = regexp.MustCompile(`^OctoPrint instance on (.+)$`)
)

// nameOf reads the name out of an announcement, and whether somebody chose it.
func nameOf(instance string) (string, bool) {
	if match := chosenName.FindStringSubmatch(instance); match != nil {
		return tidy(match[1]), true
	}

	if match := hostName.FindStringSubmatch(instance); match != nil {
		return tidy(match[1]), false
	}

	return tidy(instance), false
}

// tidy is a text from the network, cut to what a page can show.
func tidy(text string) string {
	const longest = 60

	runes := []rune(strings.Map(func(one rune) rune {
		if !unicode.IsPrint(one) {
			return -1
		}

		return one
	}, strings.ToValidUTF8(text, "")))

	return strings.TrimSpace(string(runes[:min(len(runes), longest)]))
}

// knownModel is a model this driver has a picture for, however a person spells
// it: "Creality Ender 3 V2" is the Ender-3 V2.
func knownModel(text string) (model, vendor string, ok bool) {
	plain := func(text string) string {
		return strings.Map(func(one rune) rune {
			if unicode.IsLetter(one) || unicode.IsDigit(one) {
				return unicode.ToLower(one)
			}

			return -1
		}, text)
	}

	for _, known := range models() {
		if known.Model == modelOctoPrint {
			continue
		}

		if spelled := plain(text); spelled == plain(known.Model) || spelled == plain(known.Vendor+known.Model) {
			return known.Model, known.Vendor, true
		}
	}

	return "", "", false
}
