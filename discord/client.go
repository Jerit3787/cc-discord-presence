package discord

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Opcodes for Discord IPC
const (
	opHandshake = 0
	opFrame     = 1
	opClose     = 2
	opPing      = 3
	opPong      = 4

	// maxFrameSize bounds the allocation for a single incoming frame. Discord
	// activity payloads are small; anything larger is a protocol error.
	maxFrameSize = 1 << 20

	// ioTimeout keeps a hung Discord process from blocking Connect or
	// SetActivity indefinitely.
	ioTimeout = 5 * time.Second
)

// Activity represents Discord Rich Presence activity
type Activity struct {
	Details    string     `json:"details,omitempty"`
	State      string     `json:"state,omitempty"`
	LargeImage string     `json:"large_image,omitempty"`
	LargeText  string     `json:"large_text,omitempty"`
	SmallImage string     `json:"small_image,omitempty"`
	SmallText  string     `json:"small_text,omitempty"`
	StartTime  *time.Time `json:"-"`
}

// Conn interface for both unix sockets and windows pipes
type Conn interface {
	Read(b []byte) (n int, err error)
	Write(b []byte) (n int, err error)
	Close() error
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
}

// Client handles Discord RPC connection
type Client struct {
	clientID string

	// dial is overridable in tests. NewClient sets it to connectToDiscord.
	dial func() (Conn, error)

	mu      sync.Mutex // guards conn, last and every write to conn
	conn    Conn       // nil while disconnected
	last    *Activity  // sent again after a reconnect
	writeMu sync.Mutex // orders SetActivity, ClearActivity and resend
	dropped chan struct{}
	done    chan struct{}
	closing sync.Once
}

// NewClient creates a new Discord RPC client
func NewClient(clientID string) *Client {
	c := &Client{
		clientID: clientID,
		dropped:  make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
	c.dial = c.connectToDiscord
	return c
}

// Connected reports whether the client holds a live connection to Discord.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil
}

// KeepConnected connects in the background and reconnects whenever Discord
// goes away (not started yet, quit, restarted for an update), retrying every
// interval. After each reconnect it sends the last activity again, since
// Discord forgets it with the connection. Close stops it.
func (c *Client) KeepConnected(interval time.Duration, logf func(format string, args ...any)) {
	go func() {
		waiting := false // the current outage was logged
		for {
			if !c.Connected() {
				if err := c.Connect(); err != nil {
					if !waiting {
						logf("⏳ Waiting for Discord: %v", err)
						waiting = true
					}
				} else {
					waiting = false
					logf("✓ Discord RPC connected!")
					c.resend()
				}
			}
			select {
			case <-c.done:
				return
			case <-c.dropped:
				logf("⚠ Lost the connection to Discord, reconnecting")
			case <-time.After(interval):
			}
		}
	}()
}

// Connect establishes connection to Discord and validates the READY handshake.
// The handshake runs without the lock, so a hung Discord doesn't block callers.
func (c *Client) Connect() error {
	conn, err := c.dial()
	if err != nil {
		return err
	}
	if err := c.handshake(conn); err != nil {
		conn.Close()
		return err
	}

	c.mu.Lock()
	select {
	case <-c.done: // closed while connecting
		c.mu.Unlock()
		conn.Close()
		return ErrNotConnected
	default:
	}
	old := c.conn
	c.conn = conn
	c.mu.Unlock()
	if old != nil {
		old.Close()
	}

	go c.readLoop(conn)
	return nil
}

func (c *Client) handshake(conn Conn) error {
	payload, err := json.Marshal(map[string]interface{}{
		"v":         1,
		"client_id": c.clientID,
	})
	if err != nil {
		return err
	}
	if err := writeFrame(conn, opHandshake, payload); err != nil {
		return fmt.Errorf("handshake failed: %w", err)
	}

	if err := conn.SetReadDeadline(time.Now().Add(ioTimeout)); err != nil {
		return fmt.Errorf("handshake response failed: %w", err)
	}
	opcode, response, err := receiveFrame(conn)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return fmt.Errorf("handshake response failed: %w", err)
	}
	if opcode == opClose {
		var closeFrame struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(response, &closeFrame)
		return fmt.Errorf("discord closed the connection: %d %s", closeFrame.Code, closeFrame.Message)
	}
	if opcode != opFrame {
		return fmt.Errorf("handshake failed: unexpected opcode %d", opcode)
	}

	var ready struct {
		Evt string `json:"evt"`
	}
	if err := json.Unmarshal(response, &ready); err != nil {
		return fmt.Errorf("handshake failed: invalid response: %w", err)
	}
	if ready.Evt != "READY" {
		return fmt.Errorf("handshake failed: expected READY, got %q", string(response))
	}
	return nil
}

// readLoop consumes post-handshake frames. It replies to PINGs, surfaces
// ERROR responses, and marks the connection dead on CLOSE or EOF so the next
// SetActivity can reconnect.
func (c *Client) readLoop(conn Conn) {
	for {
		opcode, payload, err := receiveFrame(conn)
		if err != nil {
			c.drop(conn)
			return
		}

		switch opcode {
		case opClose:
			c.drop(conn)
			return
		case opPing:
			c.mu.Lock()
			if c.conn == conn {
				_ = c.sendRawLocked(opPong, payload)
			}
			c.mu.Unlock()
		case opFrame:
			var envelope struct {
				Evt string `json:"evt"`
			}
			if json.Unmarshal(payload, &envelope) == nil && envelope.Evt == "ERROR" {
				fmt.Fprintf(os.Stderr, "Discord RPC error: %s\n", string(payload))
			}
		}
	}
}

// drop closes conn and forgets it if it is still the current connection, and
// wakes KeepConnected to reconnect.
func (c *Client) drop(conn Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked(conn)
}

func (c *Client) dropLocked(conn Conn) {
	if c.conn != conn || conn == nil {
		return
	}
	c.conn = nil
	conn.Close()
	select {
	case c.dropped <- struct{}{}:
	default:
	}
}

// ErrNotConnected is returned by SetActivity while Discord isn't reachable.
// The activity is kept and sent once KeepConnected reconnects.
var ErrNotConnected = errors.New("not connected")

// SetActivity updates the Discord Rich Presence
func (c *Client) SetActivity(activity Activity) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	c.last = &activity
	c.mu.Unlock()
	return c.sendActivity(activity)
}

// ClearActivity empties the card. It also forgets the last activity, so a
// reconnect doesn't bring the card back.
func (c *Client) ClearActivity() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	c.last = nil
	c.mu.Unlock()
	// SET_ACTIVITY without an activity clears it
	return c.send(opFrame, map[string]interface{}{
		"cmd":   "SET_ACTIVITY",
		"args":  map[string]interface{}{"pid": os.Getpid()},
		"nonce": fmt.Sprintf("%d", time.Now().UnixNano()),
	})
}

// resend sends the last activity again, after a reconnect.
func (c *Client) resend() {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	last := c.last
	c.mu.Unlock()
	if last != nil {
		_ = c.sendActivity(*last) // a failed write drops the connection
	}
}

func (c *Client) sendActivity(activity Activity) error {
	// Build timestamps if StartTime is set
	var timestamps map[string]int64
	if activity.StartTime != nil {
		timestamps = map[string]int64{
			"start": activity.StartTime.Unix(),
		}
	}

	// Build assets
	assets := map[string]string{}
	if activity.LargeImage != "" {
		assets["large_image"] = activity.LargeImage
	}
	if activity.LargeText != "" {
		assets["large_text"] = activity.LargeText
	}
	if activity.SmallImage != "" {
		assets["small_image"] = activity.SmallImage
	}
	if activity.SmallText != "" {
		assets["small_text"] = activity.SmallText
	}

	activityData := map[string]interface{}{}
	if activity.Details != "" {
		activityData["details"] = activity.Details
	}
	if activity.State != "" {
		activityData["state"] = activity.State
	}
	if len(assets) > 0 {
		activityData["assets"] = assets
	}
	if timestamps != nil {
		activityData["timestamps"] = timestamps
	}

	payload := map[string]interface{}{
		"cmd": "SET_ACTIVITY",
		"args": map[string]interface{}{
			"pid":      os.Getpid(),
			"activity": activityData,
		},
		"nonce": fmt.Sprintf("%d", time.Now().UnixNano()),
	}

	return c.send(opFrame, payload)
}

// Close disconnects from Discord and stops KeepConnected
func (c *Client) Close() error {
	c.closing.Do(func() { close(c.done) })
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}

// send writes one JSON frame on the current connection, dropping the
// connection when the write fails.
func (c *Client) send(opcode int, data interface{}) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendRawLocked(opcode, payload)
}

// sendRawLocked writes one complete frame with an already-encoded payload. The
// caller must hold c.mu.
func (c *Client) sendRawLocked(opcode int, payload []byte) error {
	conn := c.conn
	if conn == nil {
		return ErrNotConnected
	}
	if err := writeFrame(conn, opcode, payload); err != nil {
		c.dropLocked(conn)
		return err
	}
	return nil
}

// writeFrame writes one complete frame to conn.
func writeFrame(conn Conn, opcode int, payload []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(ioTimeout)); err != nil {
		return err
	}
	defer conn.SetWriteDeadline(time.Time{})

	// Discord IPC frame: [opcode:4bytes][length:4bytes][payload]
	buf := new(bytes.Buffer)
	binary.Write(buf, binary.LittleEndian, int32(opcode))
	binary.Write(buf, binary.LittleEndian, int32(len(payload)))
	buf.Write(payload)

	remaining := buf.Bytes()
	for len(remaining) > 0 {
		n, err := conn.Write(remaining)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		remaining = remaining[n:]
	}
	return nil
}

func (c *Client) receive() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil, fmt.Errorf("not connected")
	}
	_, payload, err := receiveFrame(c.conn)
	return payload, err
}

// receiveFrame reads one complete frame from conn.
func receiveFrame(conn Conn) (int, []byte, error) {
	header := make([]byte, 8)
	if _, err := io.ReadFull(conn, header); err != nil {
		return 0, nil, err
	}

	opcode := int(binary.LittleEndian.Uint32(header[0:4]))
	length := binary.LittleEndian.Uint32(header[4:8])
	if length > maxFrameSize {
		return opcode, nil, fmt.Errorf("frame too large: %d bytes", length)
	}

	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(conn, payload); err != nil {
			return opcode, nil, err
		}
	}
	return opcode, payload, nil
}
