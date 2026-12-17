package parity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	kit "github.com/antst/sessionbus/bus/sdk/go"
	"github.com/antst/sessionbus/bus/sdk/go/protocol"
)

// Run the installed lane worker, the ordinary SDK peer, and the real daemon.
// Only the OpenClaw gateway/ACP transport is doubled by the existing harness.
func TestParityLaneFileTransfer(t *testing.T) {
	b := newBus(t)
	t.Setenv("SESSIONBUS_SOCKET", b.sock)
	t.Setenv("SESSIONBUS_LAUNCH_TOKEN", "")
	t.Setenv("SESSIONBUS_LOCAL_KEY", "")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	offers := make(chan string, 1)
	peer, err := kit.ConnectPeerContext(ctx, kit.PeerIdentity{
		SessionID: "files", Product: "test", Info: map[string]any{}, Groups: []string{"lanetest"},
	}, func(_ context.Context, _ kit.PeerIdentity, d kit.DeliveryRequest) (kit.DeliveryReceipt, error) {
		var n struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if strings.HasPrefix(d.MessageID, "transfer-notice-") && json.Unmarshal([]byte(d.Body), &n) == nil && n.Kind == "offer" {
			select {
			case offers <- n.ID:
			default:
			}
		}
		return kit.DeliveryReceipt{Disposition: "queued_for_next_turn"}, nil
	})
	b.must(err)
	defer func() {
		peer.Shutdown()
		select {
		case <-peer.Closed():
		case <-time.After(5 * time.Second):
			t.Error("file peer did not close")
		}
	}()
	select {
	case <-peer.Ready():
	case <-ctx.Done():
		t.Fatal("file peer did not connect")
	}
	laneID := b.mustSpawn(map[string]any{"arguments": []string{"--agent", "a"}, "cwd": filepath.Join(b.roots["a"], "sub")})
	raw := func(value any) json.RawMessage {
		bytes, err := json.Marshal(value)
		b.must(err)
		return bytes
	}
	transferID := func(data json.RawMessage) string {
		var d protocol.TransferDescriptor
		b.must(json.Unmarshal(data, &d))
		if d.ID == "" {
			t.Fatalf("missing transfer id: %s", data)
		}
		return d.ID
	}
	laneRoot := filepath.Join(b.roots["a"], "sub")
	outside := t.TempDir()
	source := filepath.Join(outside, "input")
	b.must(os.WriteFile(source, []byte("peer to lane"), 0o600))
	data, err := peer.Caller.Action(ctx, "transfer.offer", raw(map[string]string{"target": laneID, "source": source}))
	b.must(err)
	incomingID := transferID(data)
	eventually(t, "the lane receives and handles the offer notice", func() bool {
		prompts := b.callerEvents("prompt")
		finished := b.callerEvents("prompt_done")
		return len(prompts) > 0 && len(finished) >= len(prompts) &&
			strings.Contains(fmt.Sprint(prompts[len(prompts)-1]["text"]), incomingID)
	})
	_, err = b.bridge.SendAction("transfer.accept", map[string]string{"id": incomingID, "destination": "incoming"})
	b.must(err)
	eventually(t, "lane receives bytes in its cwd", func() bool {
		got, err := os.ReadFile(filepath.Join(laneRoot, "incoming"))
		return err == nil && string(got) == "peer to lane"
	})

	b.must(os.WriteFile(filepath.Join(laneRoot, "output"), []byte("lane to peer"), 0o600))
	data, err = b.bridge.SendAction("transfer.offer", map[string]string{"target": "files@lanetest", "source": "output"})
	b.must(err)
	outgoingID := transferID(data)
	select {
	case got := <-offers:
		if got != outgoingID {
			t.Fatalf("offered id %s, received %s", outgoingID, got)
		}
	case <-ctx.Done():
		t.Fatal("file peer did not receive the offer")
	}
	destination := filepath.Join(outside, "received")
	_, err = peer.Caller.Action(ctx, "transfer.accept", raw(map[string]string{"id": outgoingID, "destination": destination}))
	b.must(err)
	eventually(t, "peer receives lane bytes", func() bool {
		got, err := os.ReadFile(destination)
		return err == nil && string(got) == "lane to peer"
	})

	// Pull a multi-chunk file. Wait for the request notice before binding a source.
	payload := strings.Repeat("0123456789abcdef", 65537)
	b.must(os.WriteFile(filepath.Join(laneRoot, "large"), []byte(payload), 0o600))
	pulled := filepath.Join(outside, "pulled")
	data, err = peer.Caller.Action(ctx, "transfer.request", raw(map[string]string{
		"target": laneID, "what": "large test file", "destination": pulled,
	}))
	b.must(err)
	requestID := transferID(data)
	eventually(t, "lane sees pull request", func() bool {
		// A completion notice can still have a turn open. In that case the
		// request goes to lane.steer instead of starting another ACP prompt.
		for _, prompt := range b.callerEvents("prompt") {
			if strings.Contains(fmt.Sprint(prompt["text"]), requestID) {
				return true
			}
		}
		for _, ev := range b.bridge.Log() {
			if ev.Method == "lane.steer" && strings.Contains(fmt.Sprint(ev.Params["text"]), requestID) {
				return true
			}
		}
		return false
	})
	_, err = b.bridge.SendAction("transfer.accept", map[string]string{"id": requestID, "source": "large"})
	b.must(err)
	eventually(t, "pull publishes all bytes", func() bool {
		got, err := os.ReadFile(pulled)
		return err == nil && string(got) == payload
	})

	data, err = b.bridge.SendAction("transfer.offer", map[string]string{"target": "files@lanetest", "source": "output"})
	b.must(err)
	pending := map[string]string{"id": transferID(data)}
	data, err = b.bridge.SendAction("transfer.status", pending)
	b.must(err)
	var status protocol.TransferDescriptor
	b.must(json.Unmarshal(data, &status))
	if status.ID != pending["id"] || status.State != "offered" {
		t.Fatalf("unexpected status: %s", data)
	}
	data, err = b.bridge.SendAction("transfer.cancel", pending)
	b.must(err)
	var terminal protocol.TransferTerminal
	b.must(json.Unmarshal(data, &terminal))
	if terminal.ID != status.ID || terminal.Outcome != "cancelled" {
		t.Fatalf("unexpected cancel: %s", data)
	}
	late := filepath.Join(outside, "late")
	if _, err = peer.Caller.Action(ctx, "transfer.accept", raw(map[string]string{"id": status.ID, "destination": late})); err == nil {
		t.Fatal("accepted cancelled offer")
	}
	if _, err = os.Stat(late); !os.IsNotExist(err) {
		t.Fatalf("unexpected late destination: %v", err)
	}
}
