package sessionkit

import (
	"context"
	"github.com/antst/sessionbus/bus/sdk/go/internal/rpc"
	"github.com/antst/sessionbus/bus/sdk/go/protocol"
	"testing"
	"time"
)

func TestRejectedCreationReleasesContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := newTransfers(nil)
	g := &transferGeneration{owner: o, ctx: ctx, enabled: true, wire: &rpc.Conn{}}
	b := &transferBinding{role: "source", path: "file"}
	if _, err := g.create(ctx, "transfer.offer", protocol.TransferOffer{Name: "file"}, b); err == nil {
		t.Fatal("unexpected success")
	}
	g.operations.Wait()
	if b.ctx == nil || b.ctx.Err() == nil || o.pending != 0 || g.provisional != 0 {
		t.Fatalf("ctx=%v pending=%d provisional=%d", b.ctx, o.pending, g.provisional)
	}
}

func TestStreamScheduledAfterEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &transferBinding{id: "x", role: "source", size: 4, started: true, active: true, ctx: ctx, cancel: cancel, worker: make(chan struct{}), retired: make(chan struct{})}
	g := &transferGeneration{owner: &Transfers{active: 1}, bindings: map[string]*transferBinding{"x": b}, active: 1}
	// Reproduce start's goroutine running only after end has detached the handle.
	g.end(b)
	g.stream(b)
	select {
	case <-b.retired:
	case <-time.After(time.Second):
		t.Fatal("worker did not retire")
	}
	if g.owner.active != 0 {
		t.Fatal("capacity not released")
	}
}
