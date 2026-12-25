package logwriter

import (
	"fmt"
	"io"
	"os"
	"sync"
)

// fallbackOutput serializes writes from the writer's callers and its worker.
type fallbackOutput struct {
	mu     sync.Mutex
	writer io.Writer
}

func newFallbackOutput(writer io.Writer) *fallbackOutput {
	if writer == nil {
		writer = os.Stderr
	}
	return &fallbackOutput{writer: writer}
}

func (f *fallbackOutput) writeLine(line string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	line += "\n"
	n, err := io.WriteString(f.writer, line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "log writer: failed to write fallback log: %v\n", err)
	}
	return err
}
