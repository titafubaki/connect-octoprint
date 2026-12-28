package driver

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
)

// pi is an OctoPrint that can be found and asked for a key.
type pi struct {
	id string

	mu sync.Mutex
	// decision is what the open question answers: 202, 404 or a key.
	decision string
	asked    int
	// refuses is the status a question gets, and 0 takes it.
	refuses int
	// keys are the keys that were sent to it.
	keys []string
}

func (p *pi) start(t *testing.T) *url.URL {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()

		if key := r.Header.Get("X-Api-Key"); key != "" {
			p.keys = append(p.keys, key)
		}

		switch path := r.URL.Path; {
		case path == "/plugin/discovery/discovery.xml":
			fmt.Fprintf(w, `<?xml version="1.0"?><root xmlns="urn:schemas-upnp-org:device-1-0"><device>`+
				`<friendlyName>x</friendlyName><UDN>uuid:%s</UDN></device></root>`, p.id)
		case path == "/plugin/appkeys/probe":
			w.WriteHeader(http.StatusNoContent)
		case path == "/plugin/appkeys/request" && r.Method == http.MethodPost:
			p.asked++

			if p.refuses != 0 {
				w.WriteHeader(p.refuses)

				return
			}

			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"app_token":"T1"}`)
		case path == "/plugin/appkeys/request/T1":
			switch p.decision {
			case "":
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprint(w, `{"message":"Awaiting decision"}`)
			case "no":
				w.WriteHeader(http.StatusNotFound)
			default:
				fmt.Fprintf(w, `{"api_key":%q}`, p.decision)
			}
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(server.Close)

	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	return base
}

func (p *pi) decide(decision string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.decision = decision
}

func (p *pi) seen() (int, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.asked, slices.Clone(p.keys)
}

// record renders one DNS record.
func record(name []byte, kind uint16, data []byte) []byte {
	out := binary.BigEndian.AppendUint16(slices.Clone(name), kind)
	out = binary.BigEndian.AppendUint16(out, classIN|0x8000)
	out = binary.BigEndian.AppendUint32(out, 120)
	out = binary.BigEndian.AppendUint16(out, uint16(len(data)))

	return append(out, data...)
}

func labels(parts ...string) []byte {
	var out []byte
	for _, part := range parts {
		out = append(append(out, byte(len(part))), part...)
	}

	return append(out, 0)
}

// announce answers a search as an OctoPrint does. split leaves the records
// beside the name out until they are asked for.
func announce(t *testing.T, instance string, port int, facts []string, split bool) socket {
	t.Helper()

	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })

	go func() {
		buffer := make([]byte, maxPacket)

		for {
			read, from, readErr := server.ReadFrom(buffer)
			if readErr != nil {
				return
			}

			asked := binary.BigEndian.Uint16(buffer[4:])
			reply := make([]byte, headerBytes)
			reply[2] = 0x84

			// The service name stands at 12, and the instance points to it.
			service := labels("_octoprint", "_tcp", "local")
			pointer := []byte{0xC0, headerBytes}
			own := append(append([]byte{byte(len(instance))}, instance...), pointer...)
			host := labels("octopi", "local")

			records := [][]byte{record(service, typePTR, own)}

			if !split || asked > 1 {
				srv := append([]byte{0, 0, 0, 0}, byte(port>>8), byte(port))

				var text []byte
				for _, fact := range facts {
					text = append(append(text, byte(len(fact))), fact...)
				}

				records = append(records,
					record(own, typeSRV, append(srv, host...)),
					record(own, typeTXT, text),
					record(host, typeA, []byte{127, 0, 0, 1}),
					record(host, 28, make([]byte, 16)),
				)
			}

			binary.BigEndian.PutUint16(reply[6:], uint16(len(records)))

			for _, one := range records {
				reply = append(reply, one...)
			}

			_, _ = server.WriteTo(reply, from)
			_ = read
		}
	}()

	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	return socket{conn: conn, to: server.LocalAddr()}
}

func built(t *testing.T, settings Settings) *Driver {
	t.Helper()

	d, err := New(settings, nil)
	if err != nil {
		t.Fatal(err)
	}

	return d
}

func portOf(t *testing.T, base *url.URL) int {
	t.Helper()

	port, err := strconv.Atoi(base.Port())
	if err != nil {
		t.Fatal(err)
	}

	return port
}

func TestASearchFindsAnOctoPrint(t *testing.T) {
	t.Parallel()

	for name, split := range map[string]bool{"at once": false, "in two answers": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base := (&pi{id: "ABC-1"}).start(t)
			d := built(t, Settings{})
			d.sockets = func() []socket {
				// A dot in the name is legal, and other readers stumble over it.
				return []socket{announce(t, `OctoPrint instance "Ender 3 V2. Keller"`, portOf(t, base),
					[]string{"path=/", "uuid=ABC-1", "version=1.11.8", "u=somebody", "p=secret"}, split)}
			}

			found := d.Search(t.Context())
			want := Found{
				UnitUID: unitOf("abc-1"), Name: "Ender 3 V2. Keller", Named: true, Address: base.String(), Version: "1.11.8",
			}

			if len(found) != 1 || found[0] != want {
				t.Fatalf("found %+v, expected %+v", found, want)
			}

			if len(want.UnitUID) != unitLength {
				t.Errorf("the identity %q has another length than a fingerprint", want.UnitUID)
			}
		})
	}
}

func TestASearchLeavesOutWhatIsNotNew(t *testing.T) {
	t.Parallel()

	base := (&pi{id: "known"}).start(t)
	d := built(t, Settings{})

	// It was added by hand, under a name that is not in the announcement.
	added := "http://localhost:" + base.Port()
	if _, err := d.Connect(t.Context(), connectorapi.Endpoint{Address: added}, nil); err == nil {
		t.Fatal("connected without a key")
	}

	d.sockets = func() []socket {
		return []socket{
			announce(t, "OctoPrint instance on octopi", portOf(t, base), []string{"uuid=known"}, false),
			// Another machine answers at the announced address.
			announce(t, "OctoPrint instance on other", portOf(t, base), []string{"uuid=other"}, false),
			announce(t, "OctoPrint instance on nobody", portOf(t, base), nil, false),
		}
	}

	if found := d.Search(t.Context()); len(found) != 0 {
		t.Errorf("found %+v", found)
	}
}

func TestAnAnswerThatIsNoneIsLeft(t *testing.T) {
	t.Parallel()

	heard := &answers{}
	loop := append(make([]byte, headerBytes), 0xC0, headerBytes)
	loop[2], loop[7] = 0x84, 1

	for _, message := range [][]byte{nil, {1, 2, 3}, make([]byte, headerBytes), loop, append(slices.Clone(loop[:12]), 63, 'x')} {
		heard.take(message, netip4())
	}

	if services := heard.services(); len(services) != 0 {
		t.Errorf("read %+v", services)
	}
}

func FuzzAnswers(f *testing.F) {
	f.Add(append([]byte{0, 0, 0x84, 0, 0, 0, 0, 1, 0, 0, 0, 0}, record(labels("_octoprint", "_tcp", "local"), typePTR, labels("a"))...))
	f.Fuzz(func(_ *testing.T, message []byte) {
		heard := &answers{}
		heard.take(message, netip4())
		heard.services()
		query(heard.questions())
	})
}

func TestTheNameOfAnOctoPrint(t *testing.T) {
	t.Parallel()

	for _, one := range []struct {
		instance, name, model string
		named                 bool
	}{
		{`OctoPrint instance "Creality Ender 3 V2"`, "Creality Ender 3 V2", "Ender-3 V2", true},
		{`OctoPrint instance "ender-3"`, "ender-3", "Ender-3", true},
		{"OctoPrint instance on ender3", "ender3", "Ender-3", false},
		{"Something\x00 else", "Something else", "", false},
	} {
		name, named := nameOf(one.instance)
		model, _, _ := knownModel(name)

		if name != one.name || named != one.named || model != one.model {
			t.Errorf("%q is %q, %v, %q", one.instance, name, named, model)
		}
	}
}

// eventually waits until a check holds.
func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()

	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if holds() {
			return
		}
	}

	t.Fatal("never happened: " + what)
}

func TestOctoPrintGivesAKey(t *testing.T) {
	t.Parallel()

	fake := &pi{id: "a"}
	base := fake.start(t)
	directory := t.TempDir()
	d := built(t, Settings{Directory: directory})
	// Printers that 0.3.0 added carry the option asks.
	endpoint := connectorapi.Endpoint{Address: base.String(), Options: map[string]string{"unit_uid": "U1", "asks": "true"}}

	// Without a question there is no key.
	if _, err := d.keyOf(t.Context(), endpoint, base); !errors.Is(err, ErrKey) {
		t.Fatalf("the key is %v", err)
	}

	d.keys.ask("U1")
	eventually(t, "the question", func() bool { asked, _ := fake.seen(); return asked == 1 })

	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	if _, err := d.keyOf(short, endpoint, base); !errors.Is(err, ErrWaiting) {
		t.Fatalf("while nobody answered, the key is %v", err)
	}

	// Asking again leaves the open question as it is.
	d.keys.ask("U1")

	if states := d.keys.states(); states["U1"] != KeyWaiting {
		t.Fatalf("the states are %v", states)
	}

	fake.decide("GIVEN")

	if key, err := d.keyOf(t.Context(), endpoint, base); key != "GIVEN" || err != nil {
		t.Fatalf("the key is %q, %v", key, err)
	}

	asked, sent := fake.seen()
	if asked != 1 || len(sent) != 0 {
		t.Errorf("it was asked %d times, and got the keys %v", asked, sent)
	}

	// The key outlives the program, and nobody else can read it.
	info, err := os.Stat(filepath.Join(directory, "keys.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file is %v, %v", info, err)
	}

	again := built(t, Settings{Directory: directory})
	if key, err := again.keyOf(t.Context(), endpoint, base); key != "GIVEN" || err != nil {
		t.Errorf("after a restart the key is %q, %v", key, err)
	}

	if err := again.keys.forget("U1"); err != nil {
		t.Fatal(err)
	}

	if raw, _ := os.ReadFile(filepath.Join(directory, "keys.json")); strings.Contains(string(raw), "GIVEN") {
		t.Errorf("a forgotten key is still stored: %s", raw)
	}
}

func TestOctoPrintGivesNoKey(t *testing.T) {
	t.Parallel()

	for name, one := range map[string]struct {
		fake *pi
		want KeyState
	}{
		"declined":        {&pi{decision: "no"}, KeyRefused},
		"asked too often": {&pi{refuses: http.StatusTooManyRequests}, KeyFailed},
		"plugin off":      {&pi{refuses: http.StatusNotFound}, KeyFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			base := one.fake.start(t)
			d := built(t, Settings{})

			// The question comes before the first dial, as after an approval.
			d.keys.ask("U1")

			endpoint := connectorapi.Endpoint{Address: base.String(), Options: map[string]string{"unit_uid": "U1"}}
			if key, err := d.keyOf(t.Context(), endpoint, base); key != "" || !errors.Is(err, ErrKey) {
				t.Errorf("the key is %q, %v", key, err)
			}

			if got := d.keys.states()["U1"]; got != one.want {
				t.Errorf("the state is %s, expected %s", got, one.want)
			}
		})
	}
}

func TestAForgottenQuestionGivesNothing(t *testing.T) {
	t.Parallel()

	fake := &pi{}
	base := fake.start(t)
	d := built(t, Settings{})

	d.keys.dialled("U1", base)
	d.keys.ask("U1")
	eventually(t, "the question", func() bool { asked, _ := fake.seen(); return asked == 1 })

	if err := d.keys.forget("U1"); err != nil {
		t.Fatal(err)
	}

	fake.decide("GIVEN")
	time.Sleep(2 * askEvery)

	if states := d.keys.states(); len(states) != 0 {
		t.Errorf("the states are %v", states)
	}
}

func TestTheRoutes(t *testing.T) {
	t.Parallel()

	fake := &pi{decision: "GIVEN"}
	base := fake.start(t)
	d := built(t, Settings{})
	d.sockets = func() []socket { return nil }

	var current *Driver

	routes := Routes(func() *Driver { return current })
	call := func(method, path, body string) (int, string) {
		answered := httptest.NewRecorder()
		routes.ServeHTTP(answered, httptest.NewRequest(method, path, strings.NewReader(body)))

		return answered.Code, strings.TrimSpace(answered.Body.String())
	}

	if status, _ := call("GET", "/keys", ""); status != http.StatusServiceUnavailable {
		t.Errorf("before the settings came it answers %d", status)
	}

	current = d
	d.keys.dialled("U1", base)

	if status, body := call("POST", "/ask", `{}`); status != http.StatusBadRequest || !json.Valid([]byte(body)) {
		t.Errorf("a call for no printer answers %d %s", status, body)
	}

	if status, body := call("POST", "/ask", `{"unit_uid":"U1"}`); status != http.StatusOK || body != `{"state":"waiting"}` {
		t.Errorf("asking answers %d %s", status, body)
	}

	eventually(t, "the key", func() bool { _, body := call("GET", "/keys", ""); return body == `{"keys":{"U1":"held"}}` })

	if status, body := call("POST", "/forget", `{"unit_uid":"U1"}`); status != http.StatusOK || body != `{"state":"none"}` {
		t.Errorf("forgetting answers %d %s", status, body)
	}

	if status, body := call("POST", "/search", ""); status != http.StatusOK || body != `{"found":[]}` {
		t.Errorf("searching answers %d %s", status, body)
	}
}

func netip4() netip.Addr { return netip.AddrFrom4([4]byte{127, 0, 0, 1}) }
