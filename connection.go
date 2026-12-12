package main

import (
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// connectTimeout limits establishing the TCP and SSH connection.
const connectTimeout = 15 * time.Second

// keepAliveInterval is the period of SSH keepalive requests.
const keepAliveInterval = 30 * time.Second

// Connection is an SSH connection to one server, reused by all its tasks.
type Connection struct {
	// server is the connected server.
	server *Server
	// client is the underlying SSH client.
	client *ssh.Client
	// logger prints messages for the server.
	logger *Logger
	// shell is the persistent remote shell, opened by the first shell task.
	shell *Shell
	// done stops the keepalive goroutine.
	done chan struct{}
}

/*
Connect opens an SSH connection to the server using password authentication.

Parameters:
- server: Server to connect to.
- logger: Logger of the server.

Returns:
- Established connection.
- Error when connecting or authentication fails.
 */
func Connect(server *Server, logger *Logger) (*Connection, error) {
	address := server.Address()
	algorithms, err := knownHostKeyAlgorithms(address)

	if err != nil {
		return nil, err
	}

	password := server.Pwd
	answerAll := func(name string, instruction string, questions []string, echos []bool) ([]string, error) {
		answers := make([]string, len(questions))

		for i := range answers {
			answers[i] = password
		}

		return answers, nil
	}

	config := &ssh.ClientConfig{
		User: server.User,
		Auth: []ssh.AuthMethod{
			ssh.Password(password),
			ssh.KeyboardInteractive(answerAll),
		},
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			return verifyHostKey(hostname, remote, key, logger)
		},
		HostKeyAlgorithms: algorithms,
		Timeout:           connectTimeout,
	}

	client, err := ssh.Dial("tcp", address, config)

	if err != nil {
		return nil, err
	}

	connection := &Connection{
		server: server,
		client: client,
		logger: logger,
		done:   make(chan struct{}),
	}

	go connection.keepAlive()

	return connection, nil
}

/*
KeepAlive periodically sends keepalive requests until the connection is closed.
 */
func (connection *Connection) keepAlive() {
	ticker := time.NewTicker(keepAliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-connection.done:
			return

		case <-ticker.C:
			_, _, err := connection.client.SendRequest("keepalive@openssh.com", true, nil)

			if err != nil {
				return
			}
		}
	}
}

/*
Close closes the remote shell and the SSH connection.
 */
func (connection *Connection) Close() {
	if connection.shell != nil {
		connection.shell.Close()
		connection.shell = nil
	}

	close(connection.done)
	connection.client.Close()
}

/*
RunTask executes one task on the server.

Parameters:
- task: Task to execute.

Returns:
- Error when the task fails.
 */
func (connection *Connection) RunTask(task *Task) error {
	source := strings.ReplaceAll(task.Source, ServerPlaceholder, connection.server.Name)
	destination := strings.ReplaceAll(task.Destination, ServerPlaceholder, connection.server.Name)

	switch task.Command {
	case CommandUpload:
		return Upload(connection.client, source, destination, task.fileMode, connection.logger)

	case CommandDownload:
		return Download(connection.client, source, destination, connection.logger)

	case CommandShell:
		return connection.runShell(task.Execute, "$ "+task.Execute, task.Sudo)

	case CommandAddLine:
		command := addLineCommand(task.File, task.Text)

		return connection.runShell(command, fmt.Sprintf("Add line to %s: %s", task.File, task.Text), task.Sudo)

	case CommandRemoveLine:
		command := editLinesCommand(task.File, task.CheckType, task.CheckValue, "", false)
		display := fmt.Sprintf("Remove lines from %s (%s %q)", task.File, task.CheckType, task.CheckValue)

		return connection.runShell(command, display, task.Sudo)

	case CommandReplaceLine:
		command := editLinesCommand(task.File, task.CheckType, task.CheckValue, task.Text, true)
		display := fmt.Sprintf("Replace lines in %s (%s %q) with: %s", task.File, task.CheckType, task.CheckValue, task.Text)

		return connection.runShell(command, display, task.Sudo)

	default:
		return fmt.Errorf("unknown command %q", task.Command)
	}
}

/*
RunShell executes a command in the persistent remote shell.

Parameters:
- command: Shell command line to execute.
- display: Text printed before the command runs.
- sudo: True to run the command with sudo.

Returns:
- Error when the shell fails or the command exits with a non-zero status.
 */
func (connection *Connection) runShell(command string, display string, sudo bool) error {
	if connection.shell == nil {
		shell, err := OpenShell(connection.client, connection.logger)

		if err != nil {
			return fmt.Errorf("cannot open remote shell: %w", err)
		}

		connection.shell = shell
	}

	if sudo {
		command = sudoCommand(command, connection.server.SudoPwd)
		display = "[sudo] " + display
	}

	connection.logger.Info("%s", display)
	status, err := connection.shell.Run(command)

	if err != nil {
		return err
	}

	if status != 0 {
		return fmt.Errorf("command exited with status %d", status)
	}

	return nil
}
