package credential

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// stdinName is the file name that stands for standard input.
const stdinName = "-"

// InputReader reads a file named by a flag, or standard input for "-". Secrets are taken this way,
// because a command-line argument is visible to other processes and stays in the shell history.
type InputReader struct {
	stdin io.Reader
}

// NewInputReader creates an InputReader on the process's standard input.
func NewInputReader() InputReader {
	return InputReader{stdin: os.Stdin}
}

// Read returns the content of the named file or of standard input. Empty content is an error.
func (r InputReader) Read(name string) ([]byte, error) {
	var content []byte
	var err error
	if name == stdinName {
		content, err = io.ReadAll(r.stdin)
	} else {
		content, err = os.ReadFile(name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", name, err)
	}
	if len(content) == 0 {
		return nil, errors.New("the input is empty")
	}
	return content, nil
}
