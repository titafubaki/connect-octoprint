package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The errors a connection attempt reports. The server logs them on the
// module's log tab, so each one says what to change.
var (
	// ErrAddress reports an endpoint address that is not an OctoPrint address.
	ErrAddress = errors.New("octoprint: the address is not usable")
	// ErrKey reports an OctoPrint that did not allow the access, or no longer does.
	ErrKey = errors.New("octoprint: no access")
	// ErrUnreachable reports an OctoPrint that did not answer.
	ErrUnreachable = errors.New("octoprint: no usable answer")
)

const (
	// maxReplyBytes bounds one JSON answer. A folder with thousands of files is
	// the largest one.
	maxReplyBytes = 16 << 20
	// maxReasonBytes bounds the text of a refusal.
	maxReasonBytes = 8 << 10
)

// client talks to the REST API of one OctoPrint.
type client struct {
	base    *url.URL
	key     string
	timeout time.Duration
	http    *http.Client
}

// refusal is an answer with an error status: OctoPrint was reached and said no.
type refusal struct {
	Status int
	Reason string
}

func (r *refusal) Error() string { return fmt.Sprintf("octoprint: HTTP %d: %s", r.Status, r.Reason) }

// refusedWith reports whether err is an answer with the given status.
func refusedWith(err error, status int) bool {
	refused, ok := errors.AsType[*refusal](err)

	return ok && refused.Status == status
}

// parseAddress turns "ender3.local", "10.0.0.5:5000" or a URL into the base URL
// of the API. A path is kept, for an OctoPrint behind a reverse proxy.
func parseAddress(address string) (*url.URL, error) {
	text := strings.TrimSpace(address)
	if !strings.Contains(text, "://") {
		text = "http://" + text
	}

	base, err := url.Parse(text)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAddress, err)
	}

	if (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("%w: %q, expected something like http://octopi.local", ErrAddress, address)
	}

	base.User, base.RawQuery, base.Fragment = nil, "", ""
	base.Path = strings.TrimRight(base.Path, "/")

	return base, nil
}

func newClient(base *url.URL, key string, timeout time.Duration) *client {
	return &client{
		base: base, key: key, timeout: timeout,
		http: &http.Client{
			// A redirect is an answer here and is not followed, because the
			// request that follows it would carry the API key to another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// url is the address of one API path. Each segment is escaped on its own, so a
// file name with "#", "?" or "%" reaches OctoPrint as it is.
func (c *client) url(segments ...string) string {
	return c.base.JoinPath(append([]string{"api"}, escaped(segments)...)...).String()
}

func escaped(segments []string) []string {
	out := make([]string, 0, len(segments))

	for _, segment := range segments {
		for part := range strings.SplitSeq(segment, "/") {
			if part != "" {
				out = append(out, url.PathEscape(part))
			}
		}
	}

	return out
}

// get reads one JSON answer into out.
func (c *client) get(ctx context.Context, out any, segments ...string) error {
	return c.call(ctx, http.MethodGet, c.url(segments...), nil, out)
}

// getQuery is get with a query.
func (c *client) getQuery(ctx context.Context, out any, query url.Values, segments ...string) error {
	return c.call(ctx, http.MethodGet, c.url(segments...)+"?"+query.Encode(), nil, out)
}

// post sends one JSON command. OctoPrint answers most of them with no body.
func (c *client) post(ctx context.Context, body any, segments ...string) error {
	return c.call(ctx, http.MethodPost, c.url(segments...), body, nil)
}

func (c *client) delete(ctx context.Context, segments ...string) error {
	return c.call(ctx, http.MethodDelete, c.url(segments...), nil, nil)
}

// call makes one request that is bounded by the client's timeout.
func (c *client) call(ctx context.Context, method, target string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var payload io.Reader

	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("octoprint: encode the request: %w", err)
		}

		payload = bytes.NewReader(encoded)
	}

	request, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return fmt.Errorf("octoprint: build the request: %w", err)
	}

	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	return c.do(request, out)
}

// do sends a request and reads its answer. ctx of the request bounds it.
func (c *client) do(request *http.Request, out any) error {
	if c.key != "" {
		request.Header.Set("X-Api-Key", c.key)
	}

	request.Header.Set("Accept", "application/json")

	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer response.Body.Close()

	switch {
	case response.StatusCode >= http.StatusBadRequest:
		return &refusal{Status: response.StatusCode, Reason: reasonOf(response)}
	case response.StatusCode >= http.StatusMultipleChoices:
		return fmt.Errorf("%w: it redirects to %s, so use that address",
			ErrAddress, response.Header.Get("Location"))
	}

	if out == nil {
		return nil
	}

	if err = json.NewDecoder(io.LimitReader(response.Body, maxReplyBytes)).Decode(out); err != nil {
		return fmt.Errorf("%w: %s did not answer with JSON: %w", ErrUnreachable, request.URL.Path, err)
	}

	return nil
}

// reasonOf is OctoPrint's own words for a refusal: the "error" of a JSON body,
// or the HTTP status when there is none.
func reasonOf(response *http.Response) string {
	body, _ := io.ReadAll(io.LimitReader(response.Body, maxReasonBytes)) // a partial reason is still one

	var said struct {
		Error string `json:"error"`
	}

	if json.Unmarshal(body, &said) == nil && said.Error != "" {
		return said.Error
	}

	return http.StatusText(response.StatusCode)
}
