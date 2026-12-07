package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// outputMutex serializes terminal writes coming from servers running in parallel.
var outputMutex sync.Mutex

// Logger prints messages prefixed with a server name.
type Logger struct {
	// prefix is prepended to every printed line.
	prefix string
}

// lineWriter is an io.Writer that forwards complete lines to a Logger as remote output.
type lineWriter struct {
	// logger receives complete lines.
	logger *Logger
	// pending holds an incomplete line waiting for its newline.
	pending []byte
	// mutex protects pending.
	mutex sync.Mutex
}

/*
NewLogger creates a logger for one server.

Parameters:
- serverName: Name printed in front of every line.

Returns:
- New logger.
 */
func NewLogger(serverName string) *Logger {
	return &Logger{prefix: "[" + serverName + "] "}
}

/*
Info prints an informational message.

Parameters:
- format: Format string as used by fmt.Printf.
- args: Format arguments.
 */
func (logger *Logger) Info(format string, args ...any) {
	logger.print(os.Stdout, "", fmt.Sprintf(format, args...))
}

/*
Error prints an error message to standard error.

Parameters:
- format: Format string as used by fmt.Printf.
- args: Format arguments.
 */
func (logger *Logger) Error(format string, args ...any) {
	logger.print(os.Stderr, "ERROR: ", fmt.Sprintf(format, args...))
}

/*
Output prints one line of remote command output.

Parameters:
- line: Output line without the trailing newline.
 */
func (logger *Logger) Output(line string) {
	logger.print(os.Stdout, "  | ", strings.TrimRight(line, "\r\n"))
}

/*
Writer returns a writer printing everything written to it as remote output.

Returns:
- Line buffering writer; call Flush on it to print an unfinished last line.
 */
func (logger *Logger) Writer() *lineWriter {
	return &lineWriter{logger: logger}
}

/*
Print writes a message line by line with the server prefix.

Parameters:
- out: Destination stream.
- marker: Text placed between the prefix and every line.
- message: Message, possibly containing several lines.
 */
func (logger *Logger) print(out io.Writer, marker string, message string) {
	outputMutex.Lock()
	defer outputMutex.Unlock()

	for _, line := range strings.Split(message, "\n") {
		fmt.Fprintln(out, logger.prefix+marker+strings.TrimRight(line, "\r"))
	}
}

/*
Write buffers data and prints every complete line.

Parameters:
- data: Bytes to write.

Returns:
- Number of bytes consumed (always len(data)).
- Always nil error.
 */
func (writer *lineWriter) Write(data []byte) (int, error) {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()

	writer.pending = append(writer.pending, data...)

	for {
		index := strings.IndexByte(string(writer.pending), '\n')

		if index < 0 {
			break
		}

		writer.logger.Output(string(writer.pending[:index]))
		writer.pending = writer.pending[index+1:]
	}

	return len(data), nil
}

/*
Flush prints the unfinished last line, if any.
 */
func (writer *lineWriter) Flush() {
	writer.mutex.Lock()
	defer writer.mutex.Unlock()

	if len(writer.pending) > 0 {
		writer.logger.Output(string(writer.pending))
		writer.pending = nil
	}
}
