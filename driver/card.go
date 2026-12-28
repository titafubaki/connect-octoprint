package driver

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// cardName is the SD card in the printer. It is a storage only while the printer
// says that a card is in it.
const cardName = "sdcard"

// cardEvery is how often a listing of the card asks the printer itself. Between
// two of them OctoPrint answers from its memory, and it does so whenever the
// printer has something else to do.
const cardEvery = 15 * time.Second

// cardOrigin is what OctoPrint calls the card: "printer" since version 2.
func cardOrigin(version versionReply) string {
	major, _, _ := strings.Cut(version.Server, ".")
	if number, err := strconv.Atoi(major); err == nil && number >= 2 {
		return "printer"
	}

	return cardName
}

// storageOf is the name this driver gives a storage of OctoPrint.
func storageOf(origin string) string {
	if origin == "printer" {
		return cardName
	}

	return origin
}

// card lists every file on the SD card.
func (s *Session) card(ctx context.Context) ([]fileEntry, error) {
	var reply filesReply

	query := url.Values{"recursive": {"true"}}

	last, now := s.cardRead.Load(), time.Now().UnixNano()
	if s.idle.Load() && now-last >= int64(cardEvery) && s.cardRead.CompareAndSwap(last, now) {
		// OctoPrint waits up to ten seconds for the printer here. What it
		// remembers is good enough when that takes too long.
		fresh := url.Values{"recursive": {"true"}, "force": {"true"}}
		if s.api.getQuery(ctx, &reply, fresh, "files", s.cardOrigin) == nil {
			return flat(reply.Files), nil
		}

		reply = filesReply{}
	}

	if err := s.api.getQuery(ctx, &reply, query, "files", s.cardOrigin); err != nil {
		return nil, err
	}

	return flat(reply.Files), nil
}

// flat takes the files out of their folders.
func flat(entries []fileEntry) []fileEntry {
	var out []fileEntry

	for _, entry := range entries {
		if entry.Type == typeFolder {
			out = append(out, flat(entry.Children)...)

			continue
		}

		entry.Path = strings.Trim(entry.Path, "/")
		entry.Name = path.Base(entry.Path)

		// OctoPrint 1 writes a long name with the slash of the short one.
		if entry.Display = strings.Trim(entry.Display, "/"); entry.Display != "" {
			entry.Display = path.Base(entry.Display)
		}

		out = append(out, entry)
	}

	return out
}

// onCard finds one file or folder. OctoPrint 1 lists no folders, only files with
// a longer path, so the folders are made from those.
func (s *Session) onCard(ctx context.Context, inside string) (fileEntry, error) {
	files, err := s.card(ctx)
	if err != nil {
		return fileEntry{}, err
	}

	folder := fileEntry{Name: path.Base(inside), Path: inside, Type: typeFolder}
	if inside == "" {
		folder.Name = cardName
	}

	seen := map[string]bool{}

	for _, file := range files {
		if file.Path == inside {
			return file, nil
		}

		rest := file.Path
		if inside != "" {
			var found bool
			if rest, found = strings.CutPrefix(file.Path, inside+"/"); !found {
				continue
			}
		}

		name, _, deeper := strings.Cut(rest, "/")
		if !deeper {
			folder.Children = append(folder.Children, file)

			continue
		}

		if !seen[name] {
			seen[name] = true
			folder.Children = append(folder.Children,
				fileEntry{Name: name, Path: path.Join(inside, name), Type: typeFolder})
		}
	}

	if inside != "" && len(folder.Children) == 0 {
		return fileEntry{}, &refusal{Status: http.StatusNotFound, Reason: "there is no such file on the SD card"}
	}

	return folder, nil
}

// The time a pause of a print from the card is watched, and how often.
const (
	pauseWatch = 4 * time.Second
	pauseLook  = 250 * time.Millisecond
)

// pause holds the print.
//
// OctoPrint 1.11 and 2.0 take the first position a paused card print reports for
// a print that somebody started at the printer, and say that it prints while the
// printer stands still. That position comes within seconds and only once, so the
// pause is asked for again when it happens.
func (s *Session) pause(ctx context.Context) error {
	mark := s.pauses.Add(1)

	if err := s.sendPause(ctx); err != nil || !s.fromCard.Load() {
		return err
	}

	go func() {
		watch, cancel := context.WithTimeout(context.Background(), pauseWatch)
		defer cancel()

		for {
			select {
			case <-watch.Done():
				return
			case <-s.done:
				return
			case <-time.After(pauseLook):
			}

			reading, err := readMachine(watch, s.api)
			if err != nil || s.pauses.Load() != mark { // or it was resumed or stopped from here
				return
			}

			// OctoPrint says "pausing" from the moment it takes the command, so a
			// print that runs now was started again by that report.
			if reading.state() == statePrinting {
				_ = s.sendPause(watch) // the next reading shows what came of it

				return
			}
		}
	}()

	return nil
}

func (s *Session) sendPause(ctx context.Context) error {
	return s.api.post(ctx, map[string]string{"command": "pause", "action": "pause"}, "job")
}
