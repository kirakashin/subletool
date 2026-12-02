package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/kirakashin/subtool/internal/events"
)

// startJob claims the single job slot. Returns false if a job is already running.
func (s *Server) startJob() (context.Context, bool) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.jobRunning {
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

// runSSEJob runs fn in the job slot and streams its events to w as text/event-stream.
// The client reads it via fetch()+ReadableStream (EventSource can't POST).
// A keepalive comment goes out every 20s; panics in fn become error events.
func (s *Server) runSSEJob(w http.ResponseWriter, name string, fn func(context.Context, events.Sink) error) {
	ctx, ok := s.startJob()
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"a job is already running — cancel it first"}`))
		return
	}
	defer s.finishJob()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, canFlush := w.(http.Flusher)
	var mu sync.Mutex
	write := func(chunk string) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprint(w, chunk)
		if canFlush {
			flusher.Flush()
		}
	}
	send := events.Sink(func(ev events.Event) {
		if data, err := json.Marshal(ev); err == nil {
			write("data: " + string(data) + "\n\n")
		}
	})

	keepCtx, stopKeepalive := context.WithCancel(context.Background())
	defer stopKeepalive()
	go func() {
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				write(": keepalive\n\n")
			case <-keepCtx.Done():
				return
			}
		}
	}()

	defer func() {
		if r := recover(); r != nil {
			log.Printf("[%s] panic: %v", name, r)
			send.Error(fmt.Sprintf("panic in %s: %v", name, r))
		}
	}()

	log.Printf("[%s] started", name)
	err := fn(ctx, send)
	switch {
	case err == nil:
		log.Printf("[%s] done", name)
	case ctx.Err() != nil:
		log.Printf("[%s] cancelled", name)
		send.Error("Job cancelled.")
	default:
		log.Printf("[%s] error: %v", name, err)
		send.Error(err.Error())
	}
}
