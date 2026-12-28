package driver

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// maxAskBytes bounds the body of a request. It names one printer.
const maxAskBytes = 1 << 10

var (
	errNoUnit  = errors.New("unit_uid says which printer this is, and it is missing")
	errStarted = errors.New("the extension is still starting")
)

// Routes are the calls the page of this module makes. The server checks who may
// make them: whoever sees this module may read, and whoever may operate it may
// do the rest. No answer carries a key.
//
// current is the driver in use, and answers nil until the settings arrived.
func Routes(current func() *Driver) http.Handler {
	mux := http.NewServeMux()

	handle := func(pattern string, do func(*Driver, http.ResponseWriter, *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if d := current(); d != nil {
				do(d, w, r)

				return
			}

			refuse(w, http.StatusServiceUnavailable, "octoprint/STARTING", errStarted)
		})
	}

	handle("POST /search", func(d *Driver, w http.ResponseWriter, r *http.Request) {
		found := d.Search(r.Context())
		if found == nil {
			found = []Found{}
		}

		answer(w, map[string]any{"found": found})
	})

	handle("GET /keys", func(d *Driver, w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"keys": d.keys.states()})
	})

	handle("GET /links", func(d *Driver, w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"links": d.Links(), "auto": d.auto})
	})

	handle("POST /connect", func(d *Driver, w http.ResponseWriter, r *http.Request) {
		unit, ok := unitIn(w, r)
		if !ok {
			return
		}

		if err := d.Reach(r.Context(), unit); err != nil {
			refuse(w, http.StatusConflict, "octoprint/NOT_CONNECTED", err)

			return
		}

		answer(w, map[string]any{"state": LinkConnecting})
	})

	handle("POST /ask", func(d *Driver, w http.ResponseWriter, r *http.Request) {
		if unit, ok := unitIn(w, r); ok {
			d.keys.ask(unit)
			answer(w, map[string]any{"state": KeyWaiting})
		}
	})

	handle("POST /forget", func(d *Driver, w http.ResponseWriter, r *http.Request) {
		unit, ok := unitIn(w, r)
		if !ok {
			return
		}

		if err := d.keys.forget(unit); err != nil {
			refuse(w, http.StatusInternalServerError, "octoprint/NOT_STORED", err)

			return
		}

		answer(w, map[string]any{"state": KeyNone})
	})

	return mux
}

func unitIn(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		UnitUID string `json:"unit_uid"`
	}

	err := json.NewDecoder(io.LimitReader(r.Body, maxAskBytes)).Decode(&body)
	if err != nil || body.UnitUID == "" {
		refuse(w, http.StatusBadRequest, "octoprint/NO_PRINTER", errNoUnit)

		return "", false
	}

	return body.UnitUID, true
}

func answer(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")

	_ = json.NewEncoder(w).Encode(body)
}

// refuse answers one refusal as RFC 9457 names it, which the web app can show.
func refuse(w http.ResponseWriter, status int, code string, err error) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "about:blank", "status": status, "code": code, "title": "the call was not accepted",
		"detail": err.Error(), "params": map[string]any{}, "retryable": status >= http.StatusInternalServerError,
	})
}
