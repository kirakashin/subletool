package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/kirakashin/subletool/internal/events"
)

// startJob claims the single job slot. Returns false if a job or an update is already running.
func (s *Server) startJob() (context.Context, bool) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.jobRunning || s.updating {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.jobRunning, s.jobCancel = true, cancel
	return ctx, true
}

func (s *Server) finishJob() {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.jobRunning = false
	if s.jobCancel != nil {
		s.jobCancel()
		s.jobCancel = nil
	}
}

// cancelJob cancels the running job; returns false if none is running.
func (s *Server) cancelJob() bool {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.jobCancel == nil {
		return false
	}
	s.jobCancel()
	return true
}

// Shutdown cancels the running job (if any) and waits until it has stopped or ctx is done,
// so child processes like ffmpeg are killed before the program exits.
func (s *Server) Shutdown(ctx context.Context) {
	s.cancelJob()
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for s.isJobRunning() {
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) isJobRunning() bool {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	return s.jobRunning
}

// safeGo runs fn in a goroutine; a panic is logged and passed to onPanic instead of
// killing the process (recover only works in the goroutine that panicked).
func safeGo(wg *sync.WaitGroup, onPanic func(any), fn func()) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("panic: %v\n%s", r, debug.Stack())
				onPanic(r)
			}
		}()
		fn()
	}()
}

// sseStream writes events to one SSE response from a single goroutine, so a slow or
// vanished client never blocks the job: events queue in a buffer, and when it is full
// ordinary events are dropped (terminal done/error events wait briefly instead).
type sseStream struct {
	mu     sync.Mutex
	closed bool
	ch     chan []byte
	done   chan struct{}
}

func newSSEStream(w http.ResponseWriter) *sseStream {
	st := &sseStream{ch: make(chan []byte, 2048), done: make(chan struct{})}
	rc := http.NewResponseController(w)
	go func() {
		defer close(st.done)
		keepalive := time.NewTicker(20 * time.Second)
		defer keepalive.Stop()
		broken := false
		write := func(b []byte) {
			if broken {
				return
			}
			rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := w.Write(b); err != nil {
				broken = true
				return
			}
			if err := rc.Flush(); err != nil {
				broken = true
			}
		}
		for {
			select {
			case b, ok := <-st.ch:
				if !ok {
					return
				}
				write(b)
			case <-keepalive.C:
				write([]byte(": keepalive\n\n"))
			}
		}
	}()
	return st
}

func (st *sseStream) send(ev events.Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	b := []byte("data: " + string(data) + "\n\n")
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return
	}
	select {
	case st.ch <- b:
	default:
		if ev.Type == "done" || ev.Type == "error" {
			select {
			case st.ch <- b:
			case <-time.After(5 * time.Second):
			}
		}
	}
}

// close flushes queued events and stops the writer.
func (st *sseStream) close() {
	st.mu.Lock()
	st.closed = true
	close(st.ch)
	st.mu.Unlock()
	<-st.done
}

// runSSEJob runs fn in the job slot and streams its events to w as text/event-stream.
// The client reads it via fetch()+ReadableStream (EventSource can't POST).
func (s *Server) runSSEJob(w http.ResponseWriter, name string, fn func(context.Context, events.Sink) error) {
	ctx, ok := s.startJob()
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"Уже идёт задача — дождитесь её окончания или остановите."}`))
		return
	}
	defer s.finishJob()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	st := newSSEStream(w)
	defer st.close()
	send := events.Sink(st.send)

	defer func() {
		if r := recover(); r != nil {
			log.Printf("[%s] panic: %v\n%s", name, r, debug.Stack())
			send.Error(fmt.Sprintf("внутренняя ошибка в %s: %v", name, r))
		}
	}()

	log.Printf("[%s] started", name)
	err := fn(ctx, send)
	switch {
	case err == nil:
		log.Printf("[%s] done", name)
	case ctx.Err() != nil:
		log.Printf("[%s] cancelled", name)
		send.Error("Остановлено.")
	default:
		log.Printf("[%s] error: %v", name, err)
		send.Error(err.Error())
	}
}
