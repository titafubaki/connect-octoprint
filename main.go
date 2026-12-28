// Command octoprint is a driver module for Prusa Connect. It lets the server
// reach printers that hang on an OctoPrint, and it serves the calls its page
// makes to find one and to get a key from it.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/prusa3d/prusa-connect/sdk/driverwire"
	"github.com/prusa3d/prusa-connect/sdk/extension"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"github.com/prusa3d/prusa-connect/sdk/wire"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"

	"github.com/titafubaki/connect-octoprint/driver"
)

const (
	name    = "octoprint"
	version = extension.Version("0.5.0")
)

// openAPI describes the calls in driver/routes.go. The server publishes it.
//
//go:embed openapi.json
var openAPI []byte

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		os.Exit(1)
	}
}

// run is driverwire.Run with routes, which that one does not serve. It answers
// the server on standard input and output until the server goes.
func run(ctx context.Context) error {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	line, err := wire.Handshake{
		Protocol: wire.ProtocolMajor, MinMinor: wire.MinMinor, MaxMinor: wire.MaxMinor, Address: wire.StdioAddress,
	}.Line()
	if err != nil {
		return fmt.Errorf("render the handshake: %w", err)
	}

	if _, err = os.Stdout.WriteString(line); err != nil {
		return fmt.Errorf("write the handshake: %w", err)
	}

	serves := wirerpc.Methods{}

	conn, err := wirerpc.NewConn(stdio{}, wirerpc.Options{Role: wirerpc.RoleChild, Methods: serves, Logger: log})
	if err != nil {
		return fmt.Errorf("build the session: %w", err)
	}

	module := driverwire.NewModule(conn, log)
	defer module.Close()

	maps.Copy(serves, module.Handlers())
	maps.Copy(serves, lifecycle(module, log))

	if err = conn.Serve(ctx); err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	return nil
}

func lifecycle(module *driverwire.Module, log *slog.Logger) wirerpc.Methods {
	var current atomic.Pointer[driver.Driver]

	return wirerpc.Methods{
		wirerpc.MethodInfo: func(context.Context, wirerpc.Call) (any, error) {
			return routesapi.Describe(wirerpc.Info{
				Name: name, Version: version, Contract: wirerpc.Contract,
				Serves: append(driverwire.Methods(), wirerpc.MethodConfigure),
			}, openAPI)
		},
		// The server sends the settings before it makes any other call.
		wirerpc.MethodConfigure: wirerpc.ConfigureGranted(
			func(_ context.Context, raw json.RawMessage, grants wirerpc.Grants) error {
				settings, err := driver.DecodeSettings(raw)
				if err != nil {
					return err
				}

				settings.Directory = grants.Data

				built, err := driver.New(settings, log)
				if err != nil {
					return err
				}

				current.Store(built)

				return module.Use(built)
			}),
		wirerpc.MethodShutdown: func(context.Context, wirerpc.Call) (any, error) {
			module.Close()

			return nil, nil
		},
		routesapi.MethodServe: routesapi.Serve(driver.Routes(current.Load)),
	}
}

// stdio is the channel to the server.
type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return os.Stdin.Close() }
