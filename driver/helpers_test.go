package driver_test

import (
	"errors"

	"github.com/prusa3d/prusa-connect/sdk/fault"
)

// params are the parameters of a fault, for a test that looks for one.
func params(err error) []fault.Param {
	if raised, ok := errors.AsType[*fault.Fault](err); ok {
		return raised.Params()
	}

	return nil
}
