package driver

import (
	_ "embed"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
)

// The capabilities of this dialect. Every key is one Prusa printers have too,
// so the web app draws its own controls for them.
const (
	verbStatus      connectorapi.Capability = "core.command.send_state_info"
	verbStart       connectorapi.Capability = "core.command.start_print"
	argStartPath    connectorapi.Capability = "core.command.start_print#path"
	verbPause       connectorapi.Capability = "core.command.pause_print"
	verbResume      connectorapi.Capability = "core.command.resume_print"
	verbStop        connectorapi.Capability = "core.command.stop_print"
	verbNozzle      connectorapi.Capability = "core.command.set_nozzle_temperature"
	argNozzleTarget connectorapi.Capability = "core.command.set_nozzle_temperature#nozzle_temperature"
	argNozzleTool   connectorapi.Capability = "core.command.set_nozzle_temperature#tool"
	verbBed         connectorapi.Capability = "core.command.set_bed_temperature"
	argBedTarget    connectorapi.Capability = "core.command.set_bed_temperature#bed_temperature"
	verbHome        connectorapi.Capability = "core.command.home"
	argHomeAxis     connectorapi.Capability = "core.command.home#axis"
	verbMove        connectorapi.Capability = "core.command.move"
	argMoveFeedrate connectorapi.Capability = "core.command.move#feedrate"
	argMoveX        connectorapi.Capability = "core.command.move#x"
	argMoveY        connectorapi.Capability = "core.command.move#y"
	verbMoveZ       connectorapi.Capability = "core.command.move_z"
	argZFeedrate    connectorapi.Capability = "core.command.move_z#feedrate"
	argZDistance    connectorapi.Capability = "core.command.move_z#distance"
	verbMoveE       connectorapi.Capability = "core.command.move_e"
	argEFeedrate    connectorapi.Capability = "core.command.move_e#feedrate"
	argELength      connectorapi.Capability = "core.command.move_e#length"
	verbSteppersOff connectorapi.Capability = "core.command.disable_steppers"
	verbGCode       connectorapi.Capability = "core.command.send_gcode"
	argGCode        connectorapi.Capability = "core.command.send_gcode#gcode"
	argFileInfoPath                         = connectorapi.VerbSendFileInfo + "#path"
	argFolderPath                           = connectorapi.VerbCreateFolder + "#path"
	argDeleteFile                           = connectorapi.VerbDeleteFile + "#path"
	argDeleteFolder                         = connectorapi.VerbDeleteFolder + "#path"
)

// The highest targets this driver passes on, in degrees Celsius. OctoPrint does
// not know the limits of the machine. The firmware of the printer still holds
// its own.
const (
	nozzleCeiling = 300
	bedCeiling    = 120
)

// The fastest move this driver passes on, in millimeters per minute, and the
// longest piece of filament one command moves, in millimeters. OctoPrint has no
// limit for either, and the firmware slows a move down to its own.
const (
	feedrateCeiling = 30000
	extrudeCeiling  = 200
)

func baseline() connectorapi.Set {
	path := connectorapi.Value{Flag: true, Kind: connectorapi.KindString, Required: true}

	return connectorapi.Set{
		verbStatus:      {Flag: true},
		verbStart:       {Flag: true},
		argStartPath:    path,
		verbPause:       {Flag: true},
		verbResume:      {Flag: true},
		verbStop:        {Flag: true},
		verbNozzle:      {Flag: true},
		argNozzleTarget: target(nozzleCeiling),
		argNozzleTool:   {Flag: true, Kind: connectorapi.KindInteger, HasMin: true},
		verbBed:         {Flag: true},
		argBedTarget:    target(bedCeiling),

		verbHome:        {Flag: true},
		argHomeAxis:     {Flag: true, Kind: connectorapi.KindString, Supported: homeAxes()},
		verbMove:        {Flag: true},
		argMoveFeedrate: feedrate(),
		argMoveX:        {Flag: true, Kind: connectorapi.KindNumber, Unit: connectorapi.UnitMillimeter},
		argMoveY:        {Flag: true, Kind: connectorapi.KindNumber, Unit: connectorapi.UnitMillimeter},
		verbMoveZ:       {Flag: true},
		argZFeedrate:    feedrate(),
		argZDistance:    {Flag: true, Kind: connectorapi.KindNumber, Required: true, Unit: connectorapi.UnitMillimeter},
		verbMoveE:       {Flag: true},
		argEFeedrate:    feedrate(),
		argELength: within0(connectorapi.Value{
			Flag: true, Kind: connectorapi.KindNumber, Required: true, Unit: connectorapi.UnitMillimeter,
		}, extrudeCeiling),
		verbSteppersOff: {Flag: true},
		verbGCode:       {Flag: true},
		argGCode:        {Flag: true, Kind: connectorapi.KindString, Required: true, Limit: maxGCode, HasLimit: true},

		connectorapi.VerbSendInfo:             {Flag: true},
		connectorapi.VerbSendFileInfo:         {Flag: true},
		argFileInfoPath:                       path,
		connectorapi.VerbCreateFolder:         {Flag: true},
		argFolderPath:                         path,
		connectorapi.VerbDeleteFile:           {Flag: true},
		argDeleteFile:                         path,
		connectorapi.VerbDeleteFolder:         {Flag: true},
		argDeleteFolder:                       path,
		connectorapi.VerbFileUpload:           {Flag: true},
		connectorapi.VerbFileUploadSequential: {Flag: true},
	}
}

func target(ceiling float64) connectorapi.Value {
	return connectorapi.Value{
		Flag: true, Kind: connectorapi.KindInteger, Required: true,
		HasMin: true, Limit: ceiling, HasLimit: true, Unit: connectorapi.UnitCelsius,
	}
}

func feedrate() connectorapi.Value {
	return connectorapi.Value{
		Flag: true, Kind: connectorapi.KindInteger, Required: true,
		Min: 1, HasMin: true, Limit: feedrateCeiling, HasLimit: true, Unit: connectorapi.UnitMillimeterPerMinute,
	}
}

// within0 bounds a distance to reach in both directions.
func within0(value connectorapi.Value, reach float64) connectorapi.Value {
	value.Min, value.HasMin, value.Limit, value.HasLimit = -reach, true, reach, true

	return value
}

// probe narrows the baseline to what the printer profile in OctoPrint says the
// machine has.
func probe(machine printerProfile) connectorapi.Set {
	claimed := baseline()

	if !machine.HeatedBed {
		delete(claimed, verbBed)
		delete(claimed, argBedTarget)
	}

	// No move is longer than the axis it moves.
	for key, reach := range map[connectorapi.Capability]float64{
		argMoveX: machine.Volume.Width, argMoveY: machine.Volume.Depth, argZDistance: machine.Volume.Height,
	} {
		if reach > 0 {
			claimed[key] = within0(claimed[key], reach)
		}
	}

	tool := claimed[argNozzleTool]
	tool.Limit, tool.HasLimit = float64(machine.heads()-1), true
	claimed[argNozzleTool] = tool

	return claimed
}

// The states this dialect reports. All but OFFLINE are words the server knows
// from Prusa printers.
const (
	stateOffline  connectorapi.StateName = "OFFLINE"
	stateBusy     connectorapi.StateName = "BUSY"
	stateIdle     connectorapi.StateName = "IDLE"
	statePrinting connectorapi.StateName = "PRINTING"
	statePaused   connectorapi.StateName = "PAUSED"
	stateFinished connectorapi.StateName = "FINISHED"
	stateStopped  connectorapi.StateName = "STOPPED"
	stateError    connectorapi.StateName = "ERROR"
)

func states() connectorapi.StateSet {
	// OctoPrint keeps the files, so they can be changed while the printer is off.
	always := []connectorapi.Capability{
		verbStatus, connectorapi.VerbSendInfo, connectorapi.VerbSendFileInfo,
		connectorapi.VerbCreateFolder, connectorapi.VerbDeleteFile, connectorapi.VerbDeleteFolder,
	}
	with := func(verbs ...connectorapi.Capability) []connectorapi.Capability {
		return append(verbs, always...)
	}
	ready := with(verbStart, verbNozzle, verbBed, verbHome, verbMove, verbMoveZ, verbMoveE, verbSteppersOff, verbGCode)

	return connectorapi.StateSet{
		States: []connectorapi.DeviceState{
			{Name: stateOffline, DisplayName: "Not connected to OctoPrint", Accepts: with(verbStart)},
			{Name: stateBusy, DisplayName: "Busy", Accepts: with()},
			{Name: stateIdle, DisplayName: "Idle", Accepts: ready},
			{Name: statePrinting, DisplayName: "Printing", Accepts: with(verbPause, verbStop, verbNozzle, verbBed, verbGCode)},
			{Name: statePaused, DisplayName: "Paused", Accepts: with(verbResume, verbStop, verbNozzle, verbBed, verbMoveE, verbGCode)},
			{Name: stateFinished, DisplayName: "Finished", Accepts: ready},
			{Name: stateStopped, DisplayName: "Stopped", Accepts: ready},
			{Name: stateError, DisplayName: "Error", Accepts: with(verbStart)},
		},
		Transitions: []connectorapi.Transition{
			{From: stateIdle, To: statePrinting, Verb: verbStart},
			{From: stateFinished, To: statePrinting, Verb: verbStart},
			{From: stateStopped, To: statePrinting, Verb: verbStart},
			// A start connects the printer first.
			{From: stateOffline, To: statePrinting, Verb: verbStart},
			{From: stateError, To: statePrinting, Verb: verbStart},
			{From: statePrinting, To: statePaused, Verb: verbPause},
			{From: statePaused, To: statePrinting, Verb: verbResume},
			{From: statePrinting, To: stateStopped, Verb: verbStop},
			{From: statePaused, To: stateStopped, Verb: verbStop},
			// What the machine does by itself, or a person in OctoPrint.
			{From: stateIdle, To: statePrinting},
			{From: statePrinting, To: statePaused},
			{From: statePaused, To: statePrinting},
			{From: statePrinting, To: stateStopped},
			{From: statePaused, To: stateStopped},
			{From: statePrinting, To: stateFinished},
			{From: stateFinished, To: statePrinting},
			{From: stateStopped, To: statePrinting},
			{From: stateOffline, To: stateBusy},
			{From: stateOffline, To: stateIdle},
			{From: stateOffline, To: statePrinting},
			{From: stateBusy, To: stateOffline},
			{From: stateBusy, To: stateIdle},
			{From: stateBusy, To: stateError},
			{From: stateIdle, To: stateOffline},
			{From: stateFinished, To: stateOffline},
			{From: stateStopped, To: stateOffline},
			{From: statePrinting, To: stateOffline},
			{From: statePaused, To: stateOffline},
			{From: stateIdle, To: stateError},
			{From: statePrinting, To: stateError},
			{From: stateError, To: stateOffline},
			{From: stateError, To: stateBusy},
		},
	}
}

// modelOctoPrint is the model of a machine nobody named.
const modelOctoPrint = "OctoPrint"

//go:embed artwork.svg
var artwork []byte

// Dialect is what the server has to know before the module runs. module.yaml
// carries it, and manifest_test.go keeps the two equal.
func Dialect() connectorapi.Dialect {
	return connectorapi.Dialect{
		Brands: []string{"OctoPrint"},
		Needs:  connectorapi.NeedsAddress,
		Models: models(),
		States: states(),
	}
}

func models() []connectorapi.DeviceModel {
	drawing := connectorapi.Artwork{MediaType: connectorapi.ArtworkSVG, Bytes: artwork}

	return []connectorapi.DeviceModel{
		{Model: modelOctoPrint, DisplayName: "OctoPrint printer", Vendor: defaultVendor, Artwork: drawing},
		{Model: "Ender-3", DisplayName: "Ender-3", Vendor: "Creality", Artwork: drawing},
		{Model: "Ender-3 V2", DisplayName: "Ender-3 V2", Vendor: "Creality", Artwork: drawing},
	}
}

// Baseline is the other half of what module.yaml carries.
func Baseline() connectorapi.Set { return baseline() }
