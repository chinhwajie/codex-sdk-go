// Package codex provides a Go client for the Codex app-server protocol.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

var ErrClosed = errors.New("codex: client closed")

// RPCError is an error returned by a JSON-RPC peer.
type RPCError struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("codex: rpc error %d: %s", e.Code, e.Message)
}

// Notification is a server message that does not expect a reply.
type Notification struct {
	Method string
	Params json.RawMessage
}

// ServerCall is a server message that expects a reply.
type ServerCall struct {
	ID     RequestID
	Method string
	Params json.RawMessage
}

// Handlers receive messages initiated by the server.
type Handlers struct {
	// OnNotification is called in wire order and may make synchronous calls.
	// Keep it responsive. If 256 notifications queue up behind it, the client
	// closes with an error.
	OnNotification func(Notification)
	// OnRequest can run concurrently. Return an *RPCError for a specific code.
	// With no handler, the client returns the JSON-RPC method-not-found error.
	OnRequest func(context.Context, ServerCall) (any, error)
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

type outgoing struct {
	ctx  context.Context
	data []byte
	sent chan error
}

// Client exchanges newline-delimited JSON messages with one app-server peer.
// Calls may run concurrently.
type Client struct {
	conn     io.ReadWriteCloser
	handlers Handlers
	ctx      context.Context
	cancel   context.CancelFunc
	output   chan outgoing
	events   chan Notification
	done     chan struct{}
	stop     sync.Once
	nextID   atomic.Int64
	mu       sync.Mutex
	pending  map[string]chan message
	err      error
}

// New owns conn and starts listening. Call Initialize followed by Initialized
// before using the rest of the API. Closing conn must unblock reads and writes.
func New(conn io.ReadWriteCloser, handlers Handlers) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{
		conn: conn, handlers: handlers, ctx: ctx, cancel: cancel,
		output: make(chan outgoing), done: make(chan struct{}),
		pending: make(map[string]chan message),
	}
	if handlers.OnNotification != nil {
		c.events = make(chan Notification, 256)
		go c.dispatchNotifications()
	}
	go c.writeLoop()
	go c.readLoop()
	return c
}

// Done is closed when the connection stops accepting RPCs.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err reports the terminal error, or nil while the connection is open.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close stops the client and closes its transport. Close is idempotent.
func (c *Client) Close() error {
	c.finish(ErrClosed)
	return nil
}

func (c *Client) finish(err error) {
	c.stop.Do(func() {
		c.mu.Lock()
		c.err = err
		close(c.done)
		c.mu.Unlock()
		c.cancel()
		_ = c.conn.Close()
	})
}

// Call sends a request and decodes its result into result. A nil params value
// omits the params field, and a nil result discards the response body.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	if method == "" {
		return errors.New("codex: empty rpc method")
	}
	raw, err := marshalParams(params)
	if err != nil {
		return err
	}
	id := strconv.FormatInt(c.nextID.Add(1), 10)
	replies := make(chan message, 1)
	c.mu.Lock()
	if err := c.err; err != nil {
		c.mu.Unlock()
		return err
	}
	c.pending[id] = replies
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.send(ctx, message{ID: json.RawMessage(id), Method: method, Params: raw}); err != nil {
		return err
	}

	var reply message
	select {
	case reply = <-replies:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		// The peer can close immediately after delivering its last response.
		select {
		case reply = <-replies:
		default:
			return c.Err()
		}
	}
	if reply.Error != nil {
		return reply.Error
	}
	if len(reply.Result) == 0 {
		return errors.New("codex: missing rpc result")
	}
	if result != nil {
		if err := json.Unmarshal(reply.Result, result); err != nil {
			return fmt.Errorf("codex: decode %s result: %w", method, err)
		}
	}
	return nil
}

// Notify sends a message that does not expect a response.
func (c *Client) Notify(ctx context.Context, method string, params any) error {
	if method == "" {
		return errors.New("codex: empty rpc method")
	}
	raw, err := marshalParams(params)
	if err != nil {
		return err
	}
	return c.send(ctx, message{Method: method, Params: raw})
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("codex: encode rpc params: %w", err)
	}
	return raw, nil
}

func call[T any](ctx context.Context, c *Client, method string, params any) (*T, error) {
	var result T
	if err := c.Call(ctx, method, params, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) send(ctx context.Context, m message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("codex: encode rpc message: %w", err)
	}
	out := outgoing{ctx: ctx, data: append(data, '\n'), sent: make(chan error, 1)}
	select {
	case c.output <- out:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.Err()
	}
	select {
	case err := <-out.sent:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		select {
		case err := <-out.sent:
			return err
		default:
			return c.Err()
		}
	}
}

func (c *Client) writeLoop() {
	for {
		select {
		case <-c.done:
			return
		case out := <-c.output:
			if err := out.ctx.Err(); err != nil {
				out.sent <- err
				continue
			}
			n, err := c.conn.Write(out.data)
			if err == nil && n != len(out.data) {
				err = io.ErrShortWrite
			}
			if err != nil {
				err = fmt.Errorf("codex: write rpc message: %w", err)
			}
			out.sent <- err
			if err != nil {
				c.finish(err)
				return
			}
		}
	}
}

func (c *Client) readLoop() {
	if c.events != nil {
		defer close(c.events)
	}
	decoder := json.NewDecoder(c.conn)
	for {
		var m message
		if err := decoder.Decode(&m); err != nil {
			c.finish(fmt.Errorf("codex: read rpc message: %w", err))
			return
		}
		switch {
		case m.Method == "":
			c.mu.Lock()
			reply := c.pending[string(m.ID)]
			delete(c.pending, string(m.ID))
			c.mu.Unlock()
			if reply != nil {
				reply <- m
			}
		case len(m.ID) > 0:
			go c.handleRequest(m)
		case c.events != nil:
			select {
			case c.events <- Notification{Method: m.Method, Params: m.Params}:
			default:
				c.finish(errors.New("codex: notification handler queue is full"))
				return
			}
		}
	}
}

func (c *Client) dispatchNotifications() {
	for event := range c.events {
		c.handlers.OnNotification(event)
	}
}

func (c *Client) handleRequest(m message) {
	reply := message{ID: m.ID}
	var err error
	if c.handlers.OnRequest == nil {
		reply.Error = &RPCError{Code: -32601, Message: "method not found"}
	} else {
		var result any
		result, err = c.handlers.OnRequest(c.ctx, ServerCall{ID: m.ID, Method: m.Method, Params: m.Params})
		if err == nil {
			reply.Result, err = json.Marshal(result)
		}
		if err != nil && (!errors.As(err, &reply.Error) || reply.Error == nil) {
			reply.Error = &RPCError{Code: -32603, Message: "internal error"}
		}
	}
	if reply.Error != nil && len(reply.Error.Data) > 0 && !json.Valid(reply.Error.Data) {
		reply.Error = &RPCError{Code: -32603, Message: "internal error"}
	}
	_ = c.send(c.ctx, reply)
}
