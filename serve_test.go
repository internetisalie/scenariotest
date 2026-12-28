package scenariotest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type serveReply struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Error  string `json:"error"`
}

func parseReplies(t *testing.T, data string) []serveReply {
	t.Helper()
	var replies []serveReply
	for _, line := range strings.Split(strings.TrimSuffix(data, "\n"), "\n") {
		var reply serveReply
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("reply %q is not JSON: %v", line, err)
		}
		replies = append(replies, reply)
	}
	return replies
}

func TestServeLinesAndContinueOnFailure(t *testing.T) {
	var seen []string
	execute := func(doc []byte) (string, error) {
		seen = append(seen, string(doc))
		switch string(doc) {
		case "{click: Apply, role: button}":
			return "Updated\n", nil
		case "{expect: Missing}":
			return "", errors.New("step 1: missing Missing")
		case "{inspect: true}":
			return "tree", nil
		default:
			return "", errors.New("unexpected document")
		}
	}
	var out bytes.Buffer
	input := "\n  \n{click: Apply, role: button}\r\n{expect: Missing}\n\t\n{inspect: true}"
	if err := Serve(strings.NewReader(input), &out, execute); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	wantSeen := []string{"{click: Apply, role: button}", "{expect: Missing}", "{inspect: true}"}
	if len(seen) != len(wantSeen) {
		t.Fatalf("execute saw %q, want %q", seen, wantSeen)
	}
	for i := range wantSeen {
		if seen[i] != wantSeen[i] {
			t.Fatalf("execute[%d] = %q, want %q", i, seen[i], wantSeen[i])
		}
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d reply lines, want 3: %q", len(lines), out.String())
	}
	replies := parseReplies(t, out.String())
	want := []serveReply{
		{OK: true, Output: "Updated\n"},
		{OK: false, Error: "step 1: missing Missing"},
		{OK: true, Output: "tree"},
	}
	for i := range want {
		if replies[i] != want[i] {
			t.Fatalf("reply %d = %+v, want %+v", i, replies[i], want[i])
		}
	}
}

func TestServeEscapesMultilineOutput(t *testing.T) {
	output := "first line\nsecond\t\"quoted\" \\ line"
	var out bytes.Buffer
	execute := func([]byte) (string, error) { return output, nil }
	if err := Serve(strings.NewReader("{inspect: true}\n"), &out, execute); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	raw := out.String()
	if strings.Count(raw, "\n") != 1 || !strings.HasSuffix(raw, "\n") {
		t.Fatalf("reply must be one line, got %q", raw)
	}
	replies := parseReplies(t, raw)
	if len(replies) != 1 || !replies[0].OK || replies[0].Output != output {
		t.Fatalf("replies = %+v, want output %q", replies, output)
	}
}

func TestServeBoundedLineSize(t *testing.T) {
	called := false
	execute := func([]byte) (string, error) {
		called = true
		return "", nil
	}
	input := strings.Repeat("a", maxLineBytes+1) + "\n"
	var out bytes.Buffer
	err := Serve(strings.NewReader(input), &out, execute)
	if err == nil {
		t.Fatal("Serve accepted an overlong line")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("error %q does not clearly report the line limit", err)
	}
	if called {
		t.Fatal("execute called for an overlong line")
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected output %q", out.String())
	}
}

type failingReader struct {
	data string
	sent bool
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if r.data == "" {
		r.sent = true
	}
	return n, nil
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestServeStreamErrors(t *testing.T) {
	execute := func([]byte) (string, error) { return "ok", nil }

	readErr := errors.New("read broke")
	var out bytes.Buffer
	err := Serve(&failingReader{data: "{inspect: true}\n", err: readErr}, &out, execute)
	if !errors.Is(err, readErr) {
		t.Fatalf("read error = %v, want %v", err, readErr)
	}

	writeErr := errors.New("write broke")
	err = Serve(strings.NewReader("{inspect: true}\n"), failingWriter{err: writeErr}, execute)
	if !errors.Is(err, writeErr) {
		t.Fatalf("write error = %v, want %v", err, writeErr)
	}
}

func TestServeRepliesBeforeEOF(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	done := make(chan error, 1)
	execute := func(doc []byte) (string, error) {
		return "reply to " + string(doc), nil
	}
	go func() { done <- Serve(inR, outW, execute) }()

	if _, err := io.WriteString(inW, "{inspect: true}\n"); err != nil {
		t.Fatalf("write input: %v", err)
	}
	lineCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(outR).ReadString('\n')
		if err != nil {
			errCh <- err
			return
		}
		lineCh <- line
	}()
	var line string
	select {
	case line = <-lineCh:
	case err := <-errCh:
		t.Fatalf("read reply: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not reply before EOF")
	}
	replies := parseReplies(t, line)
	if len(replies) != 1 || !replies[0].OK || replies[0].Output != "reply to {inspect: true}" {
		t.Fatalf("reply = %q", line)
	}
	if err := inW.Close(); err != nil {
		t.Fatalf("close input: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not finish after EOF")
	}
}
