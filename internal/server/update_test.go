package server

import "testing"

func TestUpdateBlocksJobs(t *testing.T) {
	s := &Server{}
	if _, ok := s.startJob(); !ok {
		t.Fatal("first job must start")
	}
	if s.beginUpdate() {
		t.Error("update must not start while a job runs")
	}
	s.finishJob()
	if !s.beginUpdate() {
		t.Fatal("update must start when idle")
	}
	if s.beginUpdate() {
		t.Error("second update must not start")
	}
	if _, ok := s.startJob(); ok {
		t.Error("job must not start during an update")
	}
	s.endUpdate()
	if _, ok := s.startJob(); !ok {
		t.Error("job must start after a failed update")
	}
}
