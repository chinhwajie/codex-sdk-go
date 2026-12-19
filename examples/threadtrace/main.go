// Command threadtrace streams a new turn or prints the persisted items of a thread.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	codex "github.com/chinhwajie/codex-sdk-go"
)

func main() {
	prompt := flag.String("prompt", "", "start a thread with this prompt")
	threadID := flag.String("thread", "", "read an existing thread's history")
	flag.Parse()
	if (*prompt == "") == (*threadID == "") {
		log.Fatal("specify exactly one of -prompt and -thread")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, *prompt, *threadID); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

type eventRecord struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

func run(ctx context.Context, prompt, threadID string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := json.NewEncoder(os.Stdout)
	terminal := make(chan *codex.TurnCompletedNotification, 1)
	outputErr := make(chan error, 1)
	opts := &codex.Options{}
	if prompt != "" {
		opts.Handlers.OnNotification = func(event codex.Notification) {
			if err := out.Encode(eventRecord{Method: event.Method, Params: event.Params}); err != nil {
				select {
				case outputErr <- err:
				default:
				}
				return
			}
			if event.Method == codex.MethodTurnCompleted {
				value, err := event.DecodeParams()
				if err != nil {
					select {
					case outputErr <- err:
					default:
					}
					return
				}
				select {
				case terminal <- value.(*codex.TurnCompletedNotification):
				case <-ctx.Done():
				}
			}
		}
		opts.Handlers.OnRequest = func(_ context.Context, request codex.ServerCall) (any, error) {
			log.Printf("server request %s id=%s params=%s", request.Method, request.ID, request.Params)
			return nil, &codex.RPCError{Code: -32601, Message: "threadtrace does not handle server requests"}
		}
	}

	client, err := codex.Start(ctx, codex.InitializeParams{
		ClientInfo: codex.ClientInfo{Name: "threadtrace", Version: "0.1.0"},
	}, opts)
	if err != nil {
		return err
	}
	defer client.Close()

	if threadID != "" {
		return printHistory(ctx, client, out, threadID)
	}

	sandbox := codex.SandboxModeReadOnly
	thread, err := client.ThreadStart(ctx, codex.ThreadStartParams{Sandbox: &sandbox})
	if err != nil {
		return err
	}
	input, err := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{Type: "text", Text: prompt})
	if err != nil {
		return err
	}
	started, err := client.TurnStart(ctx, codex.TurnStartParams{
		ThreadID: thread.Thread.ID,
		Input:    []codex.UserInput{input},
	})
	if err != nil {
		return err
	}
	log.Printf("thread=%s turn=%s", thread.Thread.ID, started.Turn.ID)

	for {
		select {
		case event := <-terminal:
			if event.ThreadID != thread.Thread.ID || event.Turn.ID != started.Turn.ID {
				continue
			}
			if event.Turn.Status != codex.TurnStatusCompleted {
				return fmt.Errorf("turn ended with status %s", event.Turn.Status)
			}
			return nil
		case err := <-outputErr:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-client.Done():
			return client.Err()
		}
	}
}

func printHistory(ctx context.Context, client *codex.Client, out *json.Encoder, threadID string) error {
	full := codex.TurnItemsView(`"full"`)
	ascending := codex.SortDirectionAsc
	params := codex.ThreadTurnsListParams{
		ThreadID: threadID, ItemsView: &full, SortDirection: &ascending,
	}
	for {
		page, err := client.ThreadTurnsList(ctx, params)
		if err != nil {
			return err
		}
		for _, turn := range page.Data {
			if err := out.Encode(turn); err != nil {
				return err
			}
		}
		if page.NextCursor == nil {
			return nil
		}
		params.Cursor = page.NextCursor
	}
}
