package colab

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const kernelRelayTarget = "colaunch.kernel_relay.v1"

type kernelMessage struct {
	Channel string          `json:"channel"`
	Header  kernelHeader    `json:"header"`
	Parent  kernelHeader    `json:"parent_header"`
	Content json.RawMessage `json:"content"`
}

type kernelHeader struct {
	ID      string `json:"msg_id,omitempty"`
	Type    string `json:"msg_type,omitempty"`
	Session string `json:"session,omitempty"`
	User    string `json:"username,omitempty"`
	Date    string `json:"date,omitempty"`
	Version string `json:"version,omitempty"`
}

type kernelComm struct {
	ID     string      `json:"comm_id"`
	Target string      `json:"target_name,omitempty"`
	Data   kernelFrame `json:"data"`
}

// Data is base64 in the default Jupyter JSON protocol. Credits count full
// frames, independently of their size. FIN ends only its sender's direction.
type kernelFrame struct {
	Op   string `json:"op,omitempty"`
	ID   string `json:"id,omitempty"`
	Port int    `json:"port,omitempty"`
	Data []byte `json:"data,omitempty"`
	N    int    `json:"n,omitempty"`
	Code string `json:"code,omitempty"`
}

func (r *KernelRelay) send(ctx context.Context, kind string, content any) error {
	return r.sendMessage(ctx, rand.Text(), kind, content)
}

func (r *KernelRelay) sendMessage(ctx context.Context, id, kind string, content any) error {
	msg := struct {
		Channel  string       `json:"channel"`
		Header   kernelHeader `json:"header"`
		Parent   struct{}     `json:"parent_header"`
		Metadata struct{}     `json:"metadata"`
		Content  any          `json:"content"`
		Buffers  [0]struct{}  `json:"buffers"`
	}{Channel: "shell", Header: kernelHeader{
		ID: id, Type: kind, Session: r.session, User: "colaunch",
		Date: time.Now().UTC().Format(time.RFC3339Nano), Version: "5.3",
	}, Content: content}
	data, err := json.Marshal(msg)
	if err != nil || len(data) > kernelWireLimit {
		return errors.New("colab: invalid Jupyter relay message")
	}
	if err := r.ws.Write(ctx, websocket.MessageText, data); err != nil {
		return kernelIOError(ctx, err, "write channels")
	}
	return nil
}

func (r *KernelRelay) readMessage(ctx context.Context) (kernelMessage, error) {
	for {
		kind, data, err := r.ws.Read(ctx)
		if err != nil {
			return kernelMessage{}, kernelIOError(ctx, err, "read channels")
		}
		var msg kernelMessage
		if kind == websocket.MessageText && json.Unmarshal(data, &msg) == nil {
			return msg, nil
		}
	}
}

func (r *KernelRelay) bootstrap(ctx context.Context, ports []int) error {
	id := rand.Text()
	allowed, _ := json.Marshal(ports)
	code := fmt.Sprintf("%s\n_colaunch_install(%q, %q, %s, %d, %d, %d)\ndel _colaunch_install\n",
		kernelRelaySource, kernelRelayTarget, r.session, allowed, kernelFrameSize, kernelWindow, kernelStreams)
	err := r.sendMessage(ctx, id, "execute_request", map[string]any{
		"code": code, "silent": true, "store_history": false, "user_expressions": struct{}{},
		"allow_stdin": false, "stop_on_error": true,
	})
	if err != nil {
		return err
	}
	for {
		msg, err := r.readMessage(ctx)
		if err != nil {
			return err
		}
		if msg.Channel != "shell" || msg.Header.Type != "execute_reply" || msg.Parent.ID != id || msg.Parent.Session != r.session {
			continue
		}
		var result struct{ Status string }
		if json.Unmarshal(msg.Content, &result) != nil || result.Status != "ok" {
			return errors.New("colab: Jupyter Python relay bootstrap failed")
		}
		break
	}
	if err := r.sendMessage(ctx, r.commID, "comm_open", kernelComm{ID: r.commID, Target: kernelRelayTarget}); err != nil {
		return err
	}
	for {
		msg, err := r.readMessage(ctx)
		if err != nil {
			return err
		}
		comm, ok := r.relayComm(msg)
		if !ok || msg.Parent.ID != r.commID || msg.Parent.Session != r.session {
			continue
		}
		if msg.Header.Type == "comm_msg" && comm.Data.Op == "ready" && comm.Data.ID == "" {
			return nil
		}
		return errors.New("colab: Jupyter relay comm was not accepted")
	}
}

func (r *KernelRelay) relayComm(msg kernelMessage) (kernelComm, bool) {
	var comm kernelComm
	if msg.Channel != "iopub" || (msg.Header.Type != "comm_msg" && msg.Header.Type != "comm_close") {
		return comm, false
	}
	ok := json.Unmarshal(msg.Content, &comm) == nil && comm.ID == r.commID
	return comm, ok
}

func (r *KernelRelay) readLoop() {
	defer r.Close()
	for {
		msg, err := r.readMessage(context.Background())
		if err != nil {
			return
		}
		if msg.Channel != "iopub" {
			continue
		}
		switch msg.Header.Type {
		case "status":
			var status struct {
				State string `json:"execution_state"`
			}
			_ = json.Unmarshal(msg.Content, &status)
			if status.State == "restarting" || status.State == "dead" {
				return
			}
		case "stream":
			var output struct{ Name, Text string }
			_ = json.Unmarshal(msg.Content, &output)
			line, _, _ := strings.Cut(strings.TrimSpace(output.Text), "\n")
			if output.Name == "stderr" && (line == "IOPub message rate exceeded." || line == "IOPub data rate exceeded.") {
				// Jupyter drops frames at its limit. Lost data or credit cannot be replayed.
				return
			}
		}
		comm, ok := r.relayComm(msg)
		if !ok {
			continue
		}
		if msg.Header.Type == "comm_close" {
			return
		}
		f := comm.Data
		if f.Op == "pong" && f.ID == "" {
			select {
			case r.pong <- struct{}{}:
			default:
			}
			continue
		}
		r.mu.Lock()
		stream := r.streams[f.ID]
		r.mu.Unlock()
		if stream != nil {
			stream.receive(f)
		}
	}
}

func (r *KernelRelay) notifyWriter() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *KernelRelay) writeFrame(frame kernelFrame) error {
	ctx, cancel := context.WithTimeout(context.Background(), kernelWriteLimit)
	defer cancel()
	return r.send(ctx, "comm_msg", kernelComm{ID: r.commID, Data: frame})
}

func (r *KernelRelay) writeLoop() {
	defer close(r.writerDone)
	defer r.Close()
	tick := time.NewTicker(kernelHeartbeat)
	defer tick.Stop()
	lastPong := time.Now()
	var batch [kernelStreams]*kernelStream
	for {
		select {
		case <-r.pong:
			lastPong = time.Now()
		default:
		}
		select {
		case <-r.done:
			return
		case <-tick.C:
			if time.Since(lastPong) >= kernelPongLimit || r.writeFrame(kernelFrame{Op: "ping"}) != nil {
				return
			}
		default:
		}
		r.mu.Lock()
		streams := batch[:0]
		for _, stream := range r.streams {
			streams = append(streams, stream)
		}
		r.mu.Unlock()
		// At most one frame per stream per pass. The WebSocket reader never
		// waits for user code to consume a stream or for a stream to write.
		wrote := false
		for _, stream := range streams {
			select {
			case <-r.done:
				return
			default:
			}
			frame, retire := stream.nextFrame()
			if retire {
				r.mu.Lock()
				delete(r.streams, stream.id)
				r.mu.Unlock()
			}
			if frame.Op != "" {
				if r.writeFrame(frame) != nil {
					return
				}
				wrote = true
			}
		}
		clear(batch[:])
		if wrote {
			continue
		}
		select {
		case <-r.done:
			return
		case <-r.wake:
		case <-r.pong:
			lastPong = time.Now()
		case <-tick.C:
			if time.Since(lastPong) >= kernelPongLimit || r.writeFrame(kernelFrame{Op: "ping"}) != nil {
				return
			}
		}
	}
}
