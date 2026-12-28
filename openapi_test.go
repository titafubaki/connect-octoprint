package main

import (
	"context"
	"testing"

	"github.com/prusa3d/prusa-connect/sdk/driverwire"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"
)

// TestTheDescriptionIsAccepted makes the check the server makes at the start.
func TestTheDescriptionIsAccepted(t *testing.T) {
	info, err := lifecycle(driverwire.NewModule(nil, nil), nil)[wirerpc.MethodInfo](context.Background(), wirerpc.Call{})
	if err != nil {
		t.Fatal(err)
	}

	if described, ok := info.(wirerpc.Info); !ok || !described.Answers(routesapi.MethodServe) {
		t.Errorf("the program does not say that it serves routes: %+v", info)
	}
}
