package main

import (
	"os"
	"strings"
	"testing"
)

// TestVersion holds the version the program reports to the one it is released
// under.
func TestVersion(t *testing.T) {
	document, err := os.ReadFile("module.yaml")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(document), "\nversion: "+string(version)+"\n") {
		t.Errorf("the program says it is %s, and module.yaml says another version", version)
	}

	if !strings.Contains(string(document), "\nname: "+name+"\n") {
		t.Errorf("the program says it is %s, and module.yaml says another name", name)
	}
}
