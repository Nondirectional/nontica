package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

type fakeServer struct {
	requests *bufio.Scanner
	respond  io.WriteCloser
	t        *testing.T
}

func newCodexRPCPipe(t *testing.T) (*codexRPC, *fakeServer) {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	rpc := newCodexRPC(nil, inWrite, outRead)
	server := &fakeServer{requests: bufio.NewScanner(inRead), respond: outWrite, t: t}
	t.Cleanup(func() {
		close(rpc.stopWriter)
		_ = inRead.Close()
		_ = outWrite.Close()
		<-rpc.readerDone
		<-rpc.writerDone
	})
	return rpc, server
}

func (s *fakeServer) request() map[string]any {
	s.t.Helper()
	if !s.requests.Scan() {
		s.t.Fatalf("missing request: %v", s.requests.Err())
	}
	var frame map[string]any
	if err := json.Unmarshal(s.requests.Bytes(), &frame); err != nil {
		s.t.Fatalf("decode request %q: %v", s.requests.Text(), err)
	}
	return frame
}

func (s *fakeServer) send(format string, args ...any) {
	s.t.Helper()
	_, _ = fmt.Fprintf(s.respond, format+"\n", args...)
}

func (s *fakeServer) reply(id any, result string) {
	s.t.Helper()
	encoded, _ := json.Marshal(id)
	s.send(`{"id":%s,"result":%s}`, encoded, result)
}

func TestCodexRPCReverseRequestGetsError(t *testing.T) {
	_, server := newCodexRPCPipe(t)
	go func() {
		server.send(`{"id":"reverse-1","method":"exec/request","params":{"cmd":"true"}}`)
	}()
	reply := server.request()
	if reply["id"] != "reverse-1" || reply["error"] == nil {
		t.Fatalf("reverse reply = %+v, want id + error only", reply)
	}
	if _, hasParams := reply["params"]; hasParams {
		t.Fatalf("reverse reply carries params: %+v", reply)
	}
}

func TestCodexRPCCorrelatesOutOfOrderResponses(t *testing.T) {
	rpc, server := newCodexRPCPipe(t)
	done := make(chan error, 2)
	for _, marker := range []string{"first", "second"} {
		go func() {
			var got string
			err := rpc.Call(t.Context(), "m", marker, &got)
			if err == nil && marker != got {
				err = fmt.Errorf("%s got reply for %s", marker, got)
			}
			done <- err
		}()
	}
	first, second := server.request(), server.request()
	for _, request := range []map[string]any{second, first} {
		server.reply(request["id"], fmt.Sprintf("%q", request["params"]))
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func TestCodexRPCNotificationNeverBlocksResponse(t *testing.T) {
	rpc, server := newCodexRPCPipe(t)
	go func() {
		request := server.request()
		for range 100 {
			server.send(`{"method":"item/update","params":{"n":1}}`)
		}
		server.reply(request["id"], `true`)
	}()
	var result bool
	if err := rpc.Call(context.Background(), "last", nil, &result); err != nil || !result {
		t.Fatalf("Call err = %v, result = %v", err, result)
	}
}

func TestCodexRPCNotificationOverflowVisible(t *testing.T) {
	rpc, server := newCodexRPCPipe(t)
	go func() {
		for range codexRPCNotifyBuffer + 2 {
			server.send(`{"method":"item/update","params":{"n":1}}`)
		}
	}()
	select {
	case <-rpc.readerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("overflow did not stop the reader")
	}
	if !errors.Is(rpc.Err(), errCodexRPCNotificationsFull) {
		t.Fatalf("Err = %v, want overflow", rpc.Err())
	}
}

func TestCodexRPCFrameTooLongStopsReader(t *testing.T) {
	rpc, server := newCodexRPCPipe(t)
	go func() {
		_, _ = fmt.Fprintf(server.respond, `{"id":"big","result":"%s"}`+"\n", strings.Repeat("x", agentStreamMaxLineBytes))
	}()
	select {
	case <-rpc.readerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("oversized frame did not stop the reader")
	}
	if !errors.Is(rpc.Err(), errCodexRPCFrameTooLong) {
		t.Fatalf("Err = %v, want frame-too-long", rpc.Err())
	}
}

func TestCodexRPCReaderCloseIsSingleOwner(t *testing.T) {
	rpc, server := newCodexRPCPipe(t)
	go func() { _ = server.respond.Close() }()
	select {
	case <-rpc.readerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not reach EOF")
	}
	select {
	case _, open := <-rpc.Notifications():
		if open {
			t.Fatal("unexpected notification")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("notification channel stayed open")
	}
}

func TestCodexRPCCancelCallKeepsTransport(t *testing.T) {
	rpc, server := newCodexRPCPipe(t)
	go func() {
		server.request()
		request := server.request()
		server.reply(request["id"], `true`)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := rpc.Call(ctx, "hung", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Call error = %v, want DeadlineExceeded", err)
	}
	var result bool
	if err := rpc.Call(context.Background(), "next", nil, &result); err != nil || !result {
		t.Fatalf("transport broke after cancel: err=%v result=%v", err, result)
	}
}
