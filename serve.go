package scenariotest

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// maxLineBytes bounds one input line so a stream cannot force unbounded
// buffering.
const maxLineBytes = 64 * 1024

// Serve reads one inline YAML document per nonblank input line and replies
// with one JSON line per command. A failed command is reported in its reply
// and leaves the stream open for later commands.
func Serve(r io.Reader, w io.Writer, execute Execute) error {
	if execute == nil {
		return errors.New("scenariotest: nil execute function")
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 4096), maxLineBytes)
	encoder := json.NewEncoder(w)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		output, err := execute([]byte(line))
		reply := struct {
			OK     bool   `json:"ok"`
			Output string `json:"output,omitempty"`
			Error  string `json:"error,omitempty"`
		}{}
		if err != nil {
			reply.OK = false
			reply.Error = err.Error()
			if reply.Error == "" {
				reply.Error = "command failed"
			}
		} else {
			reply.OK = true
			reply.Output = output
		}
		if err := encoder.Encode(reply); err != nil {
			return fmt.Errorf("scenariotest: write reply: %w", err)
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return fmt.Errorf("scenariotest: input line exceeds %d bytes", maxLineBytes)
		}
		return fmt.Errorf("scenariotest: read input: %w", err)
	}
	return nil
}
