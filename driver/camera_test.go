package driver

import "testing"

func TestWhereTheCameraIs(t *testing.T) {
	t.Parallel()

	const base = "http://ender.local/"

	for name, one := range map[string]struct{ stream, still, wantStream, wantStill string }{
		"none":           {},
		"OctoPi":         {"/webcam/?action=stream", "http://127.0.0.1:8080/?action=snapshot", base + "webcam/?action=stream", base + "webcam/?action=snapshot"},
		"no still":       {"/webcam/?action=stream", "", base + "webcam/?action=stream", base + "webcam/?action=snapshot"},
		"WebRTC":         {"webrtc://ender.local/webcam/webrtc", "http://localhost:8080/snapshot", base + "webcam/?action=stream", base + "webcam/?action=snapshot"},
		"another host":   {"http://cam.local:81/stream", "http://cam.local/shot.jpg", "http://cam.local:81/stream", "http://cam.local/shot.jpg"},
		"a local port":   {"http://127.0.0.1:8080/video", "http://127.0.0.1:8080/shot", "http://ender.local:8080/video", "http://ender.local:8080/shot"},
		"HLS":            {"/hls/live.m3u8", "/shot.jpg", "", base + "shot.jpg"},
		"RTSP":           {"rtsp://cam.local/live", "", "rtsp://cam.local/live", ""},
		"a password":     {"http://me:secret@cam.local/stream", "http://me:secret@cam.local/shot", "", ""},
		"another scheme": {"file:///etc/passwd", "javascript:alert(1)", "", ""},
	} {
		address, err := parseAddress(base)
		if err != nil {
			t.Fatal(err)
		}

		if stream, still := cameraOf(address, one.stream, one.still); stream != one.wantStream || still != one.wantStill {
			t.Errorf("%s: the stream is %q and the still %q", name, stream, still)
		}
	}
}
