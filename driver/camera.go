package driver

import (
	"context"
	"net"
	"net/url"
	"strings"
)

// webcamReply is the part of OctoPrint's settings that names its camera.
type webcamReply struct {
	Webcam struct {
		Enabled     *bool  `json:"webcamEnabled"`
		StreamURL   string `json:"streamUrl"`
		SnapshotURL string `json:"snapshotUrl"`
	} `json:"webcam"`
}

// The two addresses of mjpg-streamer and of camera-streamer, which OctoPi runs.
const (
	streamAction = "action=stream"
	stillAction  = "action=snapshot"
)

// camera is where the server can fetch the picture of OctoPrint's camera. An
// address is empty when there is none. Prusa Connect reads the camera itself, and
// not through this driver, so it needs addresses that work from outside the
// machine OctoPrint runs on.
func (s *Session) camera(ctx context.Context) (stream, still string) {
	var reply webcamReply
	if err := s.api.get(ctx, &reply, "settings"); err != nil {
		return "", ""
	}

	if enabled := reply.Webcam.Enabled; enabled != nil && !*enabled {
		return "", ""
	}

	return cameraOf(s.api.base, reply.Webcam.StreamURL, reply.Webcam.SnapshotURL)
}

func cameraOf(base *url.URL, streamText, stillText string) (stream, still string) {
	streamURL, stillURL := reachable(base, streamText), reachable(base, stillText)

	if streamURL != nil {
		switch {
		case strings.HasSuffix(strings.TrimRight(streamURL.Path, "/"), "/webrtc"):
			// The server plays no WebRTC of a camera. camera-streamer serves the
			// same picture as MJPEG beside it.
			streamURL = streamURL.ResolveReference(&url.URL{Path: "/webcam/", RawQuery: streamAction})
		case strings.HasSuffix(streamURL.Path, ".m3u8"):
			streamURL = nil
		}
	}

	// The still is usually an address only OctoPrint itself reaches, such as
	// http://127.0.0.1:8080/?action=snapshot. The stream's address is one a
	// browser reaches, and the still is beside it.
	if streamURL != nil && strings.Contains(streamURL.RawQuery, streamAction) && (stillURL == nil || isLoopback(stillText)) {
		beside := *streamURL
		beside.RawQuery = strings.Replace(beside.RawQuery, streamAction, stillAction, 1)
		stillURL = &beside
	}

	return text(streamURL), text(stillURL)
}

func text(address *url.URL) string {
	if address == nil {
		return ""
	}

	return address.String()
}

// reachable is an address of OctoPrint's settings as the server has to call it,
// or nil for none it can use. One with a password in it is left out, because
// everybody who may use the printer can read what this driver answers.
func reachable(base *url.URL, written string) *url.URL {
	address, err := url.Parse(strings.TrimSpace(written))
	if err != nil || strings.TrimSpace(written) == "" {
		return nil
	}

	resolved := base.ResolveReference(address)

	switch resolved.Scheme {
	case "webrtc":
		resolved.Scheme = "http"
	case "webrtcs":
		resolved.Scheme = "https"
	case "http", "https", "rtsp", "rtsps":
	default:
		return nil
	}

	if resolved.User != nil || resolved.Host == "" {
		return nil
	}

	if isLoopback(written) {
		host := base.Hostname()
		if port := resolved.Port(); port != "" {
			host = net.JoinHostPort(host, port)
		}

		resolved.Host = host
	}

	return resolved
}

// isLoopback reports whether an address names the machine it is written on.
func isLoopback(written string) bool {
	address, err := url.Parse(strings.TrimSpace(written))
	if err != nil {
		return false
	}

	host := address.Hostname()
	ip := net.ParseIP(host)

	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// status is the answer to a request for the state, in words.
func (s *Session) status(ctx context.Context) (any, error) {
	reading, err := readMachine(ctx, s.api)
	if err != nil {
		return nil, err
	}

	state := reading.state().String()
	lines := []string{"State: " + state}

	stream, still := s.camera(ctx)
	if stream != "" {
		lines = append(lines, "Camera stream: "+stream)
	}

	if still != "" {
		lines = append(lines, "Camera still: "+still)
	}

	// The server shows data.answer to the person who asked. The page of this
	// module reads the camera's addresses from it.
	return map[string]any{"state": state, "data": map[string]string{"answer": strings.Join(lines, "\n")}}, nil
}
