package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/connectorapi"
	"github.com/prusa3d/prusa-connect/sdk/fault"
)

// storageName is OctoPrint's own upload folder. Every upload goes there. Sending
// one on to the SD card takes minutes per megabyte over the serial line, and the
// printer can do nothing else meanwhile.
const storageName = "local"

// fileExists is the word the server knows for a name that is taken.
const fileExists = "FILE_EXISTS"

// filesReply is the root of the storage.
type filesReply struct {
	Files []fileEntry `json:"files"`
	Free  *int64      `json:"free"`
}

type fileEntry struct {
	Name     string      `json:"name"`
	Display  string      `json:"display"`
	Path     string      `json:"path"`
	Type     string      `json:"type"`
	Size     int64       `json:"size"`
	Date     int64       `json:"date"`
	Children []fileEntry `json:"children"`
	Analysis struct {
		EstimatedPrintTime float64 `json:"estimatedPrintTime"`
	} `json:"gcodeAnalysis"`
}

const (
	typeFolder = "folder"
	typeGCode  = "machinecode"
)

// file is the entry in the shape of the server.
func (e fileEntry) file(storage string) connectorapi.File {
	folder := e.Type == typeFolder
	out := connectorapi.File{
		Path: storage + "/" + e.Path, Name: e.Name, DisplayName: e.Display, Folder: folder, Modified: e.Date,
	}

	if !folder {
		out.Size = e.Size
	}

	return out
}

// printable keeps the folders and the print files. OctoPrint may hold models
// too, which nothing here can print.
func printable(storage string, entries []fileEntry) []connectorapi.File {
	var out []connectorapi.File

	for _, entry := range entries {
		if entry.Type == typeFolder || entry.Type == typeGCode {
			out = append(out, entry.file(storage))
		}
	}

	return out
}

// place is a path on one of the storages.
type place struct {
	storage string
	inside  string
}

// placeOf reads a path. It refuses one that leaves its storage and one that names
// a storage the printer does not have.
func (s *Session) placeOf(full string) (place, error) {
	if err := connectorapi.RefusePathEscape(full); err != nil {
		return place{}, err
	}

	storage, rest, _ := strings.Cut(strings.Trim(full, "/"), "/")
	if storage != storageName && (storage != cardName || !s.cardReady.Load()) {
		return place{}, connectorapi.PathNotAllowed.
			New("the printer has no such storage").
			With(fault.StringParam("path", full))
	}

	return place{storage: storage, inside: rest}, nil
}

// segments is the place in OctoPrint's own words.
func (s *Session) segments(at place) []string {
	origin := at.storage
	if origin == cardName {
		origin = s.cardOrigin
	}

	return []string{"files", origin, at.inside}
}

// Storages answers from the last reading, because the server may ask often.
// read keeps it fresh.
func (s *Session) Storages(context.Context) ([]connectorapi.Storage, error) {
	storage := connectorapi.Storage{Mountpoint: "/" + storageName, Name: storageName, Type: "OctoPrint"}
	if free := s.free.Load(); free != nil {
		storage.FreeSpace, storage.FreeSpaceKnown = *free, true
	}

	storages := []connectorapi.Storage{storage}
	if s.cardReady.Load() {
		// Read-only, because no file is sent there. One on it can be printed and
		// deleted.
		storages = append(storages, connectorapi.Storage{
			Mountpoint: "/" + cardName, Name: cardName, Type: "SD card", ReadOnly: true,
		})
	}

	return storages, nil
}

// root lists the top of the storage, and takes the free space from it.
func (s *Session) root(ctx context.Context) (filesReply, error) {
	var root filesReply

	err := s.api.get(ctx, &root, "files", storageName)
	if err == nil {
		s.free.Store(root.Free)
		s.freeStale.Store(false)
	}

	return root, err
}

// List returns one folder, or one file with what OctoPrint knows about it.
func (s *Session) List(ctx context.Context, full string) (connectorapi.Listing, error) {
	if strings.Trim(full, "/") == "" {
		storages, _ := s.Storages(ctx) // it answers from memory
		listing := connectorapi.Listing{Directory: connectorapi.File{Folder: true}}

		for _, storage := range storages {
			listing.Entries = append(listing.Entries, topOf(storage.Name))
		}

		return listing, nil
	}

	at, err := s.placeOf(full)
	if err != nil {
		return connectorapi.Listing{}, err
	}

	if at.inside == "" && at.storage == storageName {
		root, rootErr := s.root(ctx)
		if rootErr != nil {
			return connectorapi.Listing{}, listingFailure(full, rootErr)
		}

		return connectorapi.Listing{Directory: topOf(storageName), Entries: printable(storageName, root.Files)}, nil
	}

	entry, err := s.entry(ctx, at)
	if err != nil {
		return connectorapi.Listing{}, listingFailure(full, err)
	}

	directory := topOf(at.storage)
	if at.inside != "" {
		directory = entry.file(at.storage)
		directory.EstimatedSeconds = int64(entry.Analysis.EstimatedPrintTime)
	}

	return connectorapi.Listing{Directory: directory, Entries: printable(at.storage, entry.Children)}, nil
}

// topOf is a storage as the folder it is.
func topOf(storage string) connectorapi.File {
	return connectorapi.File{Path: storage, Name: storage, Folder: true}
}

func (s *Session) entry(ctx context.Context, at place) (fileEntry, error) {
	if at.storage == cardName {
		return s.onCard(ctx, at.inside)
	}

	var entry fileEntry

	return entry, s.api.get(ctx, &entry, s.segments(at)...)
}

func listingFailure(full string, err error) error {
	refused, ok := errors.AsType[*refusal](err)
	if !ok {
		return err
	}

	cause := connectorapi.ErrListingRefused
	if refused.Status == http.StatusNotFound {
		cause = errors.Join(cause, connectorapi.ErrNothingAtPath)
	}

	return connectorapi.ListingRefused.New("OctoPrint did not list that path").
		With(fault.StringParam("path", full), fault.StringParam("machine_reason", refused.Reason)).
		Wrap(cause)
}

// CreateFolder makes one folder.
func (s *Session) CreateFolder(ctx context.Context, full string) error {
	at, err := s.placeOf(full)
	if err != nil {
		return err
	}

	if at.storage == cardName {
		return changeFailure(full, &refusal{Status: http.StatusConflict, Reason: "OctoPrint makes no folders on the SD card"})
	}

	// OctoPrint answers a folder that exists with success, and the contract
	// asks for an error.
	if _, err = s.entry(ctx, at); err == nil {
		return changeFailure(full, &refusal{Status: http.StatusConflict, Reason: fileExists})
	}

	parent, name := path.Split(at.inside)

	body, kind, err := form(map[string]string{"foldername": name, "path": strings.TrimSuffix(parent, "/")})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, s.api.timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.api.url("files", storageName), body)
	if err != nil {
		return fmt.Errorf("octoprint: build the request: %w", err)
	}

	request.Header.Set("Content-Type", kind)

	return changeFailure(full, s.api.do(request, nil))
}

// form is a multipart body with no file in it.
func form(fields map[string]string) (*bytes.Buffer, string, error) {
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			return nil, "", fmt.Errorf("octoprint: build the form: %w", err)
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("octoprint: build the form: %w", err)
	}

	return body, writer.FormDataContentType(), nil
}

// DeleteFile removes one file.
func (s *Session) DeleteFile(ctx context.Context, full string) error {
	return s.remove(ctx, full, false)
}

// DeleteFolder removes one folder with everything in it, as OctoPrint does.
func (s *Session) DeleteFolder(ctx context.Context, full string) error {
	return s.remove(ctx, full, true)
}

// remove checks the kind of the entry first, because OctoPrint has one call for
// both.
func (s *Session) remove(ctx context.Context, full string, folder bool) error {
	at, err := s.placeOf(full)
	if err != nil {
		return err
	}

	if at.inside == "" {
		return changeFailure(full, &refusal{Status: http.StatusConflict, Reason: "this is the whole storage"})
	}

	entry, err := s.entry(ctx, at)
	if err != nil {
		return changeFailure(full, err)
	}

	if (entry.Type == typeFolder) != folder {
		return changeFailure(full, &refusal{Status: http.StatusConflict, Reason: "it is a " + entry.Type})
	}

	if folder && at.storage == cardName {
		return changeFailure(full, &refusal{
			Status: http.StatusConflict, Reason: "OctoPrint deletes no folders on the SD card, only files",
		})
	}

	defer s.freeStale.Store(true)
	defer s.cardRead.Store(0)

	return changeFailure(full, s.api.delete(ctx, s.segments(at)...))
}

func changeFailure(full string, err error) error {
	refused, ok := errors.AsType[*refusal](err)
	if !ok {
		return err
	}

	return connectorapi.FileChangeRefused.New("OctoPrint did not make that change").
		With(fault.StringParam("path", full), fault.StringParam("machine_reason", refused.Reason)).
		Wrap(connectorapi.ErrFileChangeRefused)
}

// startPrint selects a file and prints it. A printer that was just switched on
// is connected first, so nobody has to do that in OctoPrint.
func (s *Session) startPrint(ctx context.Context, full string) error {
	at, err := s.placeOf(full)
	if err != nil {
		return err
	}

	if err = s.ready(ctx, at.storage); err != nil {
		return err
	}

	return s.api.post(ctx, map[string]any{"command": "select", "print": true}, s.segments(at)...)
}

// Send uploads one file. It reads the content once, from its start, and only
// after it knows that the name is free and the storage has room.
func (s *Session) Send(ctx context.Context, up connectorapi.Upload) error {
	at, err := s.placeOf(up.Path)
	if err != nil {
		return err
	}

	if at.storage == cardName {
		return transferFailure(up.Path, &refusal{
			Status: http.StatusConflict, Reason: "files are not sent to the SD card, send this one to " + storageName,
		})
	}

	inside := at.inside

	if !s.sending.CompareAndSwap(false, true) {
		return connectorapi.TransferBusy.New("OctoPrint is already taking a file").
			With(fault.StringParam("path", up.Path)).
			Wrap(connectorapi.ErrTransferBusy)
	}
	defer s.sending.Store(false)

	if err = s.makeRoom(ctx, inside, up); err != nil {
		return err
	}

	defer s.freeStale.Store(true)

	landed, err := s.upload(ctx, inside, up)
	if err != nil {
		return transferFailure(up.Path, err)
	}

	return s.confirm(ctx, landed, inside, up)
}

func (s *Session) makeRoom(ctx context.Context, inside string, up connectorapi.Upload) error {
	switch _, err := s.entry(ctx, place{storage: storageName, inside: inside}); {
	case err == nil:
		return transferFailure(up.Path, &refusal{Status: http.StatusConflict, Reason: fileExists})
	case !refusedWith(err, http.StatusNotFound):
		return transferFailure(up.Path, err)
	}

	root, err := s.root(ctx)
	if err != nil {
		return transferFailure(up.Path, err)
	}

	if root.Free != nil && *root.Free < up.Content.Size() {
		return transferFailure(up.Path, &refusal{Status: http.StatusInsufficientStorage, Reason: "the storage is full"})
	}

	return nil
}

// uploadReply names where the file landed.
type uploadReply struct {
	Files map[string]struct {
		Path string `json:"path"`
	} `json:"files"`
}

// upload streams the file as a form. The form is built around the content by
// hand, so its length is known and no copy of the file is made.
func (s *Session) upload(ctx context.Context, inside string, up connectorapi.Upload) (string, error) {
	folder, name := path.Split(inside)
	frame := &bytes.Buffer{}
	writer := multipart.NewWriter(frame)

	// noOverwrite closes the gap between the check of the name and the upload.
	for field, value := range map[string]string{"path": strings.TrimSuffix(folder, "/"), "noOverwrite": "true"} {
		if err := writer.WriteField(field, value); err != nil {
			return "", fmt.Errorf("octoprint: build the form: %w", err)
		}
	}

	if _, err := writer.CreateFormFile("file", name); err != nil {
		return "", fmt.Errorf("octoprint: build the form: %w", err)
	}

	head := bytes.Clone(frame.Bytes())
	frame.Reset()

	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("octoprint: build the form: %w", err)
	}

	content, err := up.Content.Open(ctx, 0)
	if err != nil {
		return "", fmt.Errorf("octoprint: open the file: %w", err)
	}

	counted := &meter{from: content, total: up.Content.Size(), tell: up.Progress}
	counted.report()

	// The transport may still read the body when Do has returned, for an answer
	// that came early. stop makes that read fail and ends the reports.
	defer counted.stop()

	body := io.MultiReader(bytes.NewReader(head), counted, bytes.NewReader(frame.Bytes()))

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.api.url("files", storageName), body)
	if err != nil {
		return "", fmt.Errorf("octoprint: build the request: %w", err)
	}

	request.ContentLength = int64(len(head)) + up.Content.Size() + int64(frame.Len())
	request.Header.Set("Content-Type", writer.FormDataContentType())

	var reply uploadReply
	if err = s.api.do(request, &reply); err != nil {
		return "", err
	}

	return reply.Files[storageName].Path, nil
}

// confirm reads the file back. OctoPrint may store it under another name than
// the one it was sent with, when it has to clean the name up.
func (s *Session) confirm(ctx context.Context, landed, inside string, up connectorapi.Upload) error {
	found := "absent"

	if landed == inside {
		entry, err := s.entry(ctx, place{storage: storageName, inside: inside})
		if err != nil {
			return transferFailure(up.Path, err)
		}

		if entry.Size == up.Content.Size() {
			return nil
		}

		found = strconv.FormatInt(entry.Size, 10)
	} else if landed != "" {
		found = storageName + "/" + landed
	}

	return connectorapi.TransferNotOnStorage.New("OctoPrint took the file and it is not where it was sent").
		With(
			fault.StringParam("path", up.Path),
			fault.IntParam("expected_size", up.Content.Size()),
			fault.StringParam("found", found),
		).
		Wrap(connectorapi.ErrTransferFailed)
}

// transferFailure tells a refusal from a transfer that broke off.
func transferFailure(full string, err error) error {
	if refused, ok := errors.AsType[*refusal](err); ok {
		reason := refused.Reason
		if refused.Status == http.StatusConflict && strings.Contains(reason, "already exists") {
			reason = fileExists
		}

		return connectorapi.TransferRefused.New("OctoPrint did not take the file").
			With(fault.StringParam("path", full), fault.StringParam("machine_reason", reason)).
			Wrap(connectorapi.ErrTransferRefused)
	}

	return connectorapi.TransferFailed.New("the transfer to OctoPrint did not finish").
		With(fault.StringParam("path", full), fault.StringParam("reason", err.Error())).
		Wrap(errors.Join(connectorapi.ErrTransferFailed, err))
}

// reportEvery is how often a running transfer is reported.
const reportEvery = 250 * time.Millisecond

var errStopped = errors.New("octoprint: the transfer has ended")

// meter counts the bytes of a file as they leave.
type meter struct {
	mu      sync.Mutex
	from    io.ReadCloser
	total   int64
	sent    int64
	last    time.Time
	stopped bool
	tell    func(connectorapi.Progress)
}

func (m *meter) Read(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopped {
		return 0, errStopped
	}

	n, err := m.from.Read(p)
	m.sent += int64(n)

	if m.sent >= m.total || time.Since(m.last) >= reportEvery {
		m.reportLocked()
	}

	return n, err //nolint:wrapcheck // io.Reader's own errors, io.EOF among them
}

func (m *meter) report() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.reportLocked()
}

func (m *meter) reportLocked() {
	if m.tell != nil {
		m.last = time.Now()
		m.tell(connectorapi.Progress{Total: m.total, Sent: m.sent})
	}
}

// stop closes the file. A read that waits for the file ends with it, because
// the context of the transfer bounds that read.
func (m *meter) stop() {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.stopped {
		m.stopped = true
		_ = m.from.Close() // it was only read
	}
}
