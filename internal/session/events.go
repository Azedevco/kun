package session

import (
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/Azedevco/kun/internal/adb"
	"github.com/Azedevco/kun/internal/diag"
	"github.com/Azedevco/kun/internal/hot"
)

// ProtocolVersion is the "v" of every message. It grows only when a client written for the
// old version would misread the new one; new events and fields do not count
// (docs/PROTOCOL.md).
const ProtocolVersion = 1

// Session states.
const (
	StateStarting      = "starting"
	StateWaitingDevice = "waiting_device"
	StateInstalling    = "installing"
	StateLaunching     = "launching"
	StatePreparing     = "preparing"
	StateCompiling     = "compiling"
	StateSwapping      = "swapping"
	StateWatching      = "watching" // idle
	StateStopping      = "stopping"
)

// payload is the body of one event.
type payload interface{ event() string }

type (
	helloEvent struct {
		Tool    string      `json:"tool"`
		Version string      `json:"version"`
		PID     int         `json:"pid"`
		Project projectInfo `json:"project"`
	}
	projectInfo struct {
		Root   string `json:"root"`
		Name   string `json:"name"`
		Module string `json:"module"`
		AppID  string `json:"app_id"`
	}
	stateEvent struct {
		State string `json:"state"`
	}
	logEvent struct {
		Level  string `json:"level"`  // info, warn, error, debug
		Source string `json:"source"` // hot, gradle, compiler, logcat, scrcpy
		Text   string `json:"text"`
	}
	savedEvent struct {
		Files []string `json:"files"`
	}
	resultEvent      struct{ hot.Result }
	verifiedEvent    struct{ hot.Verified }
	diagnosticsEvent struct {
		Diagnostics []diag.Diagnostic `json:"diagnostics"`
	}
	deviceEvent struct {
		Status  string       `json:"status"` // ready, lost, choose, none, starting
		Serial  string       `json:"serial,omitempty"`
		Model   string       `json:"model,omitempty"`
		Devices []adb.Device `json:"devices,omitempty"`
		AVDs    []string     `json:"avds,omitempty"`
	}
	mirrorEvent struct {
		State  string `json:"state"`
		Detail string `json:"detail,omitempty"`
	}
	logcatEvent struct {
		On bool `json:"on"`
	}
	replyEvent struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Cmd    string          `json:"cmd"`
		OK     bool            `json:"ok"`
		Error  string          `json:"error,omitempty"`
		Result *hot.Result     `json:"result,omitempty"`
		Status *statusInfo     `json:"status,omitempty"`
	}
	errorEvent struct {
		Text string `json:"text"`
	}
	byeEvent struct{}

	statusInfo struct {
		State   string      `json:"state"`
		PID     int         `json:"pid"`
		Version string      `json:"version"`
		Project projectInfo `json:"project"`
		Device  string      `json:"device"`
		Mirror  string      `json:"mirror"`
		Logcat  bool        `json:"logcat"`
		Last    *hot.Result `json:"last,omitempty"`
	}
)

func (helloEvent) event() string       { return "hello" }
func (stateEvent) event() string       { return "state" }
func (logEvent) event() string         { return "log" }
func (savedEvent) event() string       { return "saved" }
func (resultEvent) event() string      { return "result" }
func (verifiedEvent) event() string    { return "verified" }
func (diagnosticsEvent) event() string { return "diagnostics" }
func (deviceEvent) event() string      { return "device" }
func (mirrorEvent) event() string      { return "mirror" }
func (logcatEvent) event() string      { return "logcat" }
func (replyEvent) event() string       { return "reply" }
func (errorEvent) event() string       { return "error" }
func (byeEvent) event() string         { return "bye" }

// encode renders {"v":1,"event":"…","time":"…",…payload…}\n.
func encode(p payload) []byte {
	head, _ := json.Marshal(struct {
		V     int    `json:"v"`
		Event string `json:"event"`
		Time  string `json:"time"`
	}{ProtocolVersion, p.event(), time.Now().Format("2006-01-02T15:04:05.000Z07:00")})
	body, err := json.Marshal(p)
	if err != nil {
		body, _ = json.Marshal(errorEvent{"cannot encode " + p.event() + ": " + err.Error()})
	}
	out := head[:len(head)-1]
	if len(body) > 2 {
		out = append(append(out, ','), body[1:]...)
	} else {
		out = append(out, '}')
	}
	return append(out, '\n')
}

// sink receives all events, in order.
type sink interface{ put(p payload) }

// bus hands events to every sink.
type bus struct {
	mu    sync.Mutex
	sinks map[sink]bool
}

func (b *bus) add(s sink) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sinks == nil {
		b.sinks = map[sink]bool{}
	}
	b.sinks[s] = true
}

func (b *bus) remove(s sink) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sinks, s)
}

func (b *bus) emit(p payload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for s := range b.sinks {
		s.put(p)
	}
}

// jsonSink writes events as lines.
type jsonSink struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *jsonSink) put(p payload) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.w.Write(encode(p))
}

// command is a request from stdin or the control socket.
type command struct {
	Cmd string          `json:"cmd"`
	ID  json.RawMessage `json:"id"`
	On  *bool           `json:"on"` // mirror, logcat: absent = toggle
	// Auto: apply as after a save of a watched file, for editors that watch themselves
	Auto bool `json:"auto"`
}
