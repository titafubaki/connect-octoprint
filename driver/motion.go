package driver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
	"github.com/prusa3d/prusa-connect/sdk/fault"
)

// errArgument reports an argument the host let through and that has no meaning
// here.
var errArgument = errors.New("octoprint: the argument is not usable")

// homeAxes is what home accepts. No axis homes all of them.
func homeAxes() []string { return []string{"X", "Y", "Z", "XY", "XZ", "YZ", "XYZ"} }

// home sends the machine to its end stops.
func (s *Session) home(ctx context.Context, axes string) error {
	if axes == "" {
		axes = "XYZ"
	}

	return s.api.post(ctx, map[string]any{
		"command": "home", "axes": strings.Split(strings.ToLower(axes), ""),
	}, "printer", "printhead")
}

// jog moves the axes by a distance from where they stand. OctoPrint switches the
// printer to relative moves for it and back.
func (s *Session) jog(ctx context.Context, feedrate string, distances map[string]string) error {
	speed, err := strconv.Atoi(feedrate)
	if err != nil {
		return fmt.Errorf("%w: feedrate: %w", errArgument, err)
	}

	body := map[string]any{"command": "jog", "speed": speed}

	for axis, text := range distances {
		if text == "" {
			continue
		}

		if body[axis], err = strconv.ParseFloat(text, 64); err != nil {
			return fmt.Errorf("%w: %s: %w", errArgument, axis, err)
		}
	}

	if len(body) == len([]string{"command", "speed"}) {
		return connectorapi.ArgumentMissing.New("a move names a distance for x, y or both").
			With(fault.StringParam("verb", verbMove.String()), fault.StringParam("argument", "x"))
	}

	return s.api.post(ctx, body, "printer", "printhead")
}

// extrude pushes filament, or pulls it back for a negative length. The firmware
// refuses it while the nozzle is cold.
func (s *Session) extrude(ctx context.Context, feedrate, length string) error {
	speed, err := strconv.Atoi(feedrate)
	if err != nil {
		return fmt.Errorf("%w: feedrate: %w", errArgument, err)
	}

	amount, err := strconv.ParseFloat(length, 64)
	if err != nil {
		return fmt.Errorf("%w: length: %w", errArgument, err)
	}

	return s.api.post(ctx, map[string]any{"command": "extrude", "amount": amount, "speed": speed}, "printer", "tool")
}

// gcodeWord is how a line has to begin: a letter and its number. OctoPrint's own
// "@" commands do not match it.
var gcodeWord = regexp.MustCompile(`^([GMT])0*([0-9]+)`)

// refusedWords are never sent. Prusa Connect promises that for every printer:
// files change only through the file commands, which check the path, and no
// firmware is flashed from here.
var refusedWords = map[string]string{
	"M28":  "a file is written through the file commands, which check the path",
	"M29":  "a file is written through the file commands, which check the path",
	"M30":  "a file is deleted through the file commands, which check the path",
	"M997": "firmware is not flashed through this server",
}

// maxGCode is the longest line, in bytes.
const maxGCode = 256

// sendGCode sends one line as it is.
func (s *Session) sendGCode(ctx context.Context, line string) error {
	line, err := checkGCode(line)
	if err != nil {
		return err
	}

	return s.api.post(ctx, map[string]string{"command": line}, "printer", "command")
}

// checkGCode refuses what is not exactly one command.
func checkGCode(line string) (string, error) {
	line = strings.TrimSpace(line)
	malformed := func(reason string) error {
		return connectorapi.GCodeMalformed.New(reason).With(fault.StringParam("gcode", line))
	}

	for _, char := range []byte(line) {
		if char < ' ' || char > '~' {
			return "", malformed("the line carries a byte outside printable ASCII")
		}
	}

	found := gcodeWord.FindStringSubmatch(strings.ToUpper(line))

	switch {
	case strings.HasPrefix(strings.ToUpper(line), "D"):
		return "", notAllowed(line, "D", "a D code reads and writes the memory of the printer")
	case found == nil:
		return "", malformed("a command starts with G, M or T followed by its number")
	}

	if word := found[1] + found[2]; refusedWords[word] != "" {
		return "", notAllowed(line, word, refusedWords[word])
	}

	return line, nil
}

func notAllowed(line, word, reason string) error {
	return connectorapi.GCodeNotAllowed.New("this server never sends that gcode word").
		With(fault.StringParam("gcode", line), fault.StringParam("word", word), fault.StringParam("reason", reason))
}
