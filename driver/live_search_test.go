package driver

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
)

// TestLiveSearch looks for real OctoPrints on the network this machine is on. It
// only reads what they show to everybody:
//
//	OCTOPRINT_SEARCH=1 go test ./driver -run LiveSearch -v
func TestLiveSearch(t *testing.T) {
	if os.Getenv("OCTOPRINT_SEARCH") == "" {
		t.Skip("OCTOPRINT_SEARCH is not set")
	}

	started := time.Now()
	found := built(t, Settings{}).Search(t.Context())

	for _, one := range found {
		t.Logf("%+v", one)
	}

	if len(found) == 0 {
		t.Errorf("found none in %s", time.Since(started))
	}
}

// TestLiveKey asks a real OctoPrint for a key, waits until somebody presses Allow
// there, and connects with it:
//
//	OCTOPRINT_ASK=http://127.0.0.1:5000 go test ./driver -run LiveKey -v
func TestLiveKey(t *testing.T) {
	address := os.Getenv("OCTOPRINT_ASK")
	if address == "" {
		t.Skip("OCTOPRINT_ASK is not set")
	}

	d := built(t, Settings{Directory: t.TempDir()})
	d.keys.ask("U1")

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	session, err := d.Connect(ctx, connectorapi.Endpoint{
		Address: address, Options: map[string]string{"unit_uid": "U1"},
	}, d.Baseline())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	t.Logf("%+v", session.Identity())

	if state := d.keys.states()["U1"]; state != KeyHeld {
		t.Errorf("the state is %s", state)
	}
}
