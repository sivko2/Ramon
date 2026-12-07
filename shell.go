package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// shellStartCommand starts a non-interactive remote shell reading commands from stdin (bash preferred).
const shellStartCommand = "if command -v bash >/dev/null 2>&1; then exec bash --noprofile --norc -s; else exec sh -s; fi"

// shellInitCommand adds system binary directories, missing in non-login sessions, to PATH.
const shellInitCommand = `PATH="$PATH:/usr/local/sbin:/usr/sbin:/sbin"; export PATH`

// Shell is a persistent remote shell kept alive for all shell tasks of a server,
// so state like the current directory (cd) is kept between tasks.
type Shell struct {
	// session is the SSH session running the shell.
	session *ssh.Session
	// stdin sends commands to the shell.
	stdin io.WriteCloser
	// stdout reads command output.
	stdout *bufio.Reader
	// stderr prints the shell's own error output.
	stderr *lineWriter
	// logger prints command output.
	logger *Logger
	// marker is a random text acting as the prompt that ends every command output.
	marker string
}

/*
OpenShell starts a persistent remote shell.

Parameters:
- client: Connected SSH client.
- logger: Logger printing command output.

Returns:
- Started shell.
- Error when the shell cannot be started.
 */
func OpenShell(client *ssh.Client, logger *Logger) (*Shell, error) {
	random := make([]byte, 16)
	_, err := rand.Read(random)

	if err != nil {
		return nil, err
	}

	session, err := client.NewSession()

	if err != nil {
		return nil, err
	}

	stdin, err := session.StdinPipe()

	if err != nil {
		session.Close()

		return nil, err
	}

	stdout, err := session.StdoutPipe()

	if err != nil {
		session.Close()

		return nil, err
	}

	stderr := logger.Writer()
	session.Stderr = stderr
	err = session.Start(shellStartCommand)

	if err != nil {
		session.Close()

		return nil, err
	}

	shell := &Shell{
		session: session,
		stdin:   stdin,
		stdout:  bufio.NewReader(stdout),
		stderr:  stderr,
		logger:  logger,
		marker:  "__RAMDEP_PROMPT_" + hex.EncodeToString(random) + "__",
	}

	_, err = shell.Run(shellInitCommand)

	if err != nil {
		shell.Close()

		return nil, err
	}

	return shell, nil
}

/*
Run executes a command line in the shell, prints its output and waits for the prompt marker.

Parameters:
- command: Shell command line to execute.

Returns:
- Exit status of the command.
- Error when the shell terminated or its output cannot be read.
 */
func (shell *Shell) Run(command string) (int, error) {
	// The command is evaluated from a quoted string so a syntax error in it cannot break the prompt marker.
	script := "eval " + shellQuote(command) + " </dev/null 2>&1\n" +
		"printf '%s %d\\n' " + shellQuote(shell.marker) + " \"$?\"\n"
	_, err := io.WriteString(shell.stdin, script)

	if err != nil {
		return -1, fmt.Errorf("cannot send command to remote shell: %w", err)
	}

	for {
		line, err := shell.stdout.ReadString('\n')
		index := strings.Index(line, shell.marker)

		if index >= 0 {
			if index > 0 {
				shell.logger.Output(line[:index])
			}

			status, convErr := strconv.Atoi(strings.TrimSpace(line[index+len(shell.marker):]))

			if convErr != nil {
				return -1, fmt.Errorf("invalid prompt from remote shell: %q", line)
			}

			return status, nil
		}

		if line != "" {
			shell.logger.Output(line)
		}

		if errors.Is(err, io.EOF) {
			shell.stderr.Flush()

			return -1, errors.New("remote shell terminated unexpectedly (did the command call 'exit'?)")
		}

		if err != nil {
			return -1, fmt.Errorf("cannot read remote shell output: %w", err)
		}
	}
}

/*
Close ends the remote shell session.
 */
func (shell *Shell) Close() {
	io.WriteString(shell.stdin, "exit\n")
	shell.stdin.Close()
	shell.session.Close()
	shell.stderr.Flush()
}

/*
ShellQuote quotes a text as a single POSIX shell word.

Parameters:
- text: Text to quote.

Returns:
- Single-quoted text safe to pass to a shell.
 */
func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

/*
SudoCommand wraps a command so it runs via sudo with the password supplied automatically.
The password is passed by the printf shell builtin, so it never appears in a process list.

Parameters:
- command: Command line to execute as root.
- password: Sudo password.

Returns:
- Wrapped command line.
 */
func sudoCommand(command string, password string) string {
	inner := "exec </dev/null\n" + command

	return "printf '%s\\n' " + shellQuote(password) + " | sudo -S -k -p '' -- bash -c " + shellQuote(inner)
}
