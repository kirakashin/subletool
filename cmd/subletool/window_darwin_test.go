package main

import (
	"testing"

	"github.com/ebitengine/purego/objc"
)

// callBlock reads the function pointer out of the block, as it must for blocks made by WebKit.
func TestCallBlock(t *testing.T) {
	var got []uintptr
	b := objc.NewBlock(func(_ objc.Block, a, b uintptr) { got = []uintptr{a, b} })
	defer b.Release()
	callBlock(b, 1, 42)
	if len(got) != 2 || got[0] != 1 || got[1] != 42 {
		t.Errorf("block got %v, want [1 42]", got)
	}
	callBlock(0) // no handler: nothing to call
}
