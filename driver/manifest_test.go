package driver

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const manifestPath = "../module.yaml"

// TestManifest holds the driver block of module.yaml to what this package
// declares. The server reads the block and never asks the program.
func TestManifest(t *testing.T) {
	document, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(string(document), "\n")

	for key, declared := range map[string]any{"dialect": Dialect(), "baseline": Baseline()} {
		encoded, err := json.Marshal(declared)
		if err != nil {
			t.Fatal(err)
		}

		want, found := "  "+key+": "+string(encoded), false

		for i, line := range lines {
			if !strings.HasPrefix(line, "  "+key+": ") {
				continue
			}

			found = true

			if line == want {
				continue
			}

			if os.Getenv("UPDATE_MANIFEST") == "" {
				t.Errorf("driver.%s in module.yaml is not what this package declares. "+
					"Run UPDATE_MANIFEST=1 go test ./driver -run TestManifest", key)

				continue
			}

			lines[i] = want
		}

		if !found {
			t.Errorf("module.yaml has no driver.%s", key)
		}
	}

	if os.Getenv("UPDATE_MANIFEST") != "" {
		if err = os.WriteFile(manifestPath, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
