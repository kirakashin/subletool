// Package events defines the progress/log events that long-running jobs emit.
// The server streams them to the browser as SSE; the job code only sees a Sink.
package events

// Event is the JSON envelope sent to the UI.
// FileIndex is 1-based (0 = no file context) so omitempty doesn't swallow index 0.
type Event struct {
	Type       string `json:"type"` // log | progress | done | error | file_status | file_progress
	Message    string `json:"message,omitempty"`
	Level      string `json:"level,omitempty"` // normal | warn | ok
	Pct        int    `json:"pct,omitempty"`
	FileIndex  int    `json:"file_index,omitempty"`
	FileStatus string `json:"file_status,omitempty"`
}

// Sink receives events. It must be safe for concurrent use.
type Sink func(Event)

func (s Sink) Log(text string)   { s(Event{Type: "log", Message: text, Level: "normal"}) }
func (s Sink) Warn(text string)  { s(Event{Type: "log", Message: text, Level: "warn"}) }
func (s Sink) OK(text string)    { s(Event{Type: "log", Message: text, Level: "ok"}) }
func (s Sink) Progress(pct int)  { s(Event{Type: "progress", Pct: pct}) }
func (s Sink) Done(text string)  { s(Event{Type: "done", Message: text}) }
func (s Sink) Error(text string) { s(Event{Type: "error", Message: text}) }

// FileStatus reports the state of file idx (0-based) in a batch.
func (s Sink) FileStatus(idx int, status, msg string) {
	s(Event{Type: "file_status", FileIndex: idx + 1, FileStatus: status, Message: msg})
}

// ForFile returns a Sink that tags every event with file idx (0-based):
// progress becomes file_progress and done becomes an ok-level log line,
// so per-file completion doesn't end the whole batch in the UI.
func (s Sink) ForFile(idx int) Sink {
	return func(ev Event) {
		switch ev.Type {
		case "progress":
			s(Event{Type: "file_progress", FileIndex: idx + 1, Pct: ev.Pct})
		case "done":
			s(Event{Type: "log", Message: ev.Message, Level: "ok", FileIndex: idx + 1})
		default:
			ev.FileIndex = idx + 1
			s(ev)
		}
	}
}
