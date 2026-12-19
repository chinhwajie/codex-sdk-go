package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"
)

func TestBidirectionalRPC(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	local, peer := net.Pipe()
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}

	events := make(chan Notification, 2)
	client := New(local, Handlers{
		OnNotification: func(event Notification) { events <- event },
		OnRequest: func(_ context.Context, call ServerCall) (any, error) {
			params, err := call.DecodeParams()
			if err != nil {
				return nil, err
			}
			if _, ok := params.(*CommandExecutionRequestApprovalParams); !ok {
				return nil, errors.New("unexpected approval payload")
			}
			return CommandExecutionRequestApprovalResponse{
				Decision: json.RawMessage(`"decline"`),
			}, nil
		},
	})
	defer client.Close()

	models := make(chan error, 1)
	go func() {
		result, err := client.ModelList(ctx, ModelListParams{})
		if err == nil && (len(result.Data) != 1 || result.Data[0].ID != "example-model") {
			err = errors.New("unexpected model list")
		}
		models <- err
	}()
	rates := make(chan error, 1)
	go func() {
		_, err := client.AccountRateLimitsRead(ctx, nil)
		rates <- err
	}()

	decoder, encoder := json.NewDecoder(peer), json.NewEncoder(peer)
	read := func() message {
		t.Helper()
		var m message
		if err := decoder.Decode(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	write := func(m message) {
		t.Helper()
		if err := encoder.Encode(m); err != nil {
			t.Fatal(err)
		}
	}

	first, second := read(), read()
	requests := map[string]message{first.Method: first, second.Method: second}
	if m, ok := requests["model/list"]; !ok || string(m.Params) != "{}" {
		t.Fatalf("model/list request = %+v", m)
	}
	if m, ok := requests["account/rateLimits/read"]; !ok || m.Params != nil {
		t.Fatalf("account/rateLimits/read request = %+v", m)
	}

	for _, delta := range []string{"one", "two"} {
		write(message{
			Method: "item/agentMessage/delta",
			Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","itemId":"item","delta":"` + delta + `"}`),
		})
	}
	write(message{
		ID:     json.RawMessage(`"approval"`),
		Method: "item/commandExecution/requestApproval",
		Params: json.RawMessage(`{}`),
	})
	if reply := read(); string(reply.ID) != `"approval"` || string(reply.Result) != `{"decision":"decline"}` {
		t.Fatalf("approval reply = %+v", reply)
	}

	results := map[string]message{
		"model/list":              {Result: json.RawMessage(`{"data":[{"id":"example-model"}]}`)},
		"account/rateLimits/read": {Error: &RPCError{Code: -32000, Message: "unavailable"}},
	}
	for _, request := range []message{second, first} {
		reply := results[request.Method]
		reply.ID = request.ID
		write(reply)
	}
	_ = peer.Close()

	select {
	case err := <-models:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-rates:
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != -32000 {
			t.Fatalf("rate limit error = %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, want := range []string{"one", "two"} {
		select {
		case event := <-events:
			params, err := event.DecodeParams()
			if err != nil {
				t.Fatal(err)
			}
			if delta, ok := params.(*AgentMessageDeltaNotification); !ok || delta.Delta != want {
				t.Fatalf("notification = %+v, want %q", params, want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestCallDeadlineWhileTransportWriteIsBlocked(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	client := New(local, Handlers{})
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := client.ModelList(ctx, ModelListParams{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("model/list error = %v, want a deadline error", err)
	}
}
