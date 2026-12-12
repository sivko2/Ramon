//go:build !windows

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testPassword is the password accepted by the test SSH server.
const testPassword = "secret"

/*
StartTestServer starts an in-process SSH server executing commands with the local bash.

Parameters:
- t: Test context.

Returns:
- Address of the server as "host:port".
 */
func startTestServer(t *testing.T) string {
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	signer, err := ssh.NewSignerFromKey(privateKey)

	if err != nil {
		t.Fatal(err)
	}

	config := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) == testPassword {
				return nil, nil
			}

			return nil, os.ErrPermission
		},
	}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		listener.Close()
	})

	go func() {
		for {
			conn, err := listener.Accept()

			if err != nil {
				return
			}

			go serveTestConnection(conn, config)
		}
	}()

	return listener.Addr().String()
}

/*
ServeTestConnection handles one SSH connection of the test server.

Parameters:
- conn: Accepted network connection.
- config: Server configuration.
 */
func serveTestConnection(conn net.Conn, config *ssh.ServerConfig) {
	_, channels, requests, err := ssh.NewServerConn(conn, config)

	if err != nil {
		return
	}

	go ssh.DiscardRequests(requests)

	for newChannel := range channels {
		channel, channelRequests, err := newChannel.Accept()

		if err != nil {
			continue
		}

		go func() {
			for request := range channelRequests {
				if request.Type != "exec" {
					request.Reply(false, nil)

					continue
				}

				length := binary.BigEndian.Uint32(request.Payload)
				command := string(request.Payload[4 : 4+length])
				request.Reply(true, nil)
				process := exec.Command("bash", "-c", command)
				process.Stdout = channel
				process.Stderr = channel.Stderr()
				stdin, _ := process.StdinPipe()

				go func() {
					io.Copy(stdin, channel)
					stdin.Close()
				}()

				status := uint32(0)
				err := process.Run()

				if exitErr, ok := err.(*exec.ExitError); ok {
					status = uint32(exitErr.ExitCode())
				} else if err != nil {
					status = 127
				}

				payload := make([]byte, 4)
				binary.BigEndian.PutUint32(payload, status)
				channel.SendRequest("exit-status", false, payload)
				channel.Close()
			}
		}()
	}
}

/*
NewTestServer creates a configured server entry for the test SSH server.

Parameters:
- t: Test context.
- address: Address of the test server.

Returns:
- Prepared server entry.
 */
func newTestServer(t *testing.T, address string) *Server {
	host, portText, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(portText)
	server := &Server{Name: "TEST", IP: host, Port: port, User: "tester"}
	err := server.prepare(1, testPassword)

	if err != nil {
		t.Fatal(err)
	}

	return server
}

/*
TestDeployment runs shell, upload and download tasks against the test server.

Parameters:
- t: Test context.
 */
func TestDeployment(t *testing.T) {
	work := t.TempDir()
	t.Setenv("HOME", filepath.Join(work, "home"))
	remote := filepath.Join(work, "remote")
	local := filepath.Join(work, "local")
	os.MkdirAll(filepath.Join(local, "conf", "sub"), 0o755)
	os.WriteFile(filepath.Join(local, "app"), []byte("binary v2"), 0o755)
	os.WriteFile(filepath.Join(local, "conf", "a.yaml"), []byte("a: 1"), 0o644)
	os.WriteFile(filepath.Join(local, "conf", "sub", "b.txt"), []byte("b"), 0o644)
	t.Chdir(local)

	server := newTestServer(t, startTestServer(t))
	tasks := []Task{
		{Command: CommandShell, Execute: "mkdir -p " + remote + "/logs && cd " + remote},
		{Command: CommandShell, Execute: "echo 'it is persistent' > cwd.txt; printf 'no newline'"},
		{Command: CommandUpload, Source: "app", Destination: remote},
		{Command: CommandUpload, Source: "conf", Destination: remote, Mode: "0600"},
		{Command: CommandShell, Execute: "echo log1 > logs/x.log; echo log2 > logs/y.log; cat app"},
		{Command: CommandDownload, Source: remote + "/logs/*.log", Destination: "out/{server}/"},
		{Command: CommandDownload, Source: remote + "/cwd.txt", Destination: "single.txt"},
		{Command: CommandDownload, Source: remote + "/conf", Destination: "copy"},
	}
	config := &Config{Servers: []Server{*server}, Tasks: tasks}

	for i := range config.Tasks {
		err := config.Tasks[i].prepare(i + 1)

		if err != nil {
			t.Fatal(err)
		}
	}

	var stop atomic.Bool
	err := runServer(config, &config.Servers[0], &stop)

	if err != nil {
		t.Fatal(err)
	}

	expected := map[string]string{
		filepath.Join(remote, "cwd.txt"):               "it is persistent\n",
		filepath.Join(remote, "app"):                   "binary v2",
		filepath.Join(remote, "conf", "sub", "b.txt"):  "b",
		filepath.Join(local, "out", "TEST", "x.log"):   "log1\n",
		filepath.Join(local, "out", "TEST", "y.log"):   "log2\n",
		filepath.Join(local, "single.txt"):             "it is persistent\n",
		filepath.Join(local, "copy", "a.yaml"):         "a: 1",
		filepath.Join(local, "copy", "sub", "b.txt"):   "b",
	}

	for path, content := range expected {
		data, err := os.ReadFile(path)

		if err != nil || string(data) != content {
			t.Errorf("%s: got %q, %v; want %q", path, data, err, content)
		}
	}

	info, err := os.Stat(filepath.Join(remote, "conf", "a.yaml"))

	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("uploaded mode: %v %v", info.Mode(), err)
	}

	knownHosts, _ := os.ReadFile(filepath.Join(work, "home", ".ssh", "known_hosts"))

	if strings.Count(string(knownHosts), "\n") != 1 {
		t.Errorf("expected exactly one stored host key, got %q", knownHosts)
	}
}

/*
TestShellErrors checks failing commands, syntax errors and host key mismatch.

Parameters:
- t: Test context.
 */
func TestShellErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := newTestServer(t, startTestServer(t))
	connection, err := Connect(server, NewLogger("TEST"))

	if err != nil {
		t.Fatal(err)
	}

	defer connection.Close()

	commands := map[string]bool{
		"false":         true,
		"echo \"broken": true,
		"ls /nonexist":  true,
		"true":          false,
	}

	for command, wantError := range commands {
		err = connection.RunTask(&Task{Command: CommandShell, Execute: command})

		if (err != nil) != wantError {
			t.Errorf("%q: error %v, want error %v", command, err, wantError)
		}
	}

	err = connection.RunTask(&Task{Command: CommandDownload, Source: "/nonexistent/file", Destination: t.TempDir()})

	if err == nil {
		t.Error("download of missing file succeeded")
	}

	// A different server on the same address must be rejected.
	otherAddress := startTestServer(t)
	other := newTestServer(t, otherAddress)
	home := os.Getenv("HOME")
	data, _ := os.ReadFile(filepath.Join(home, ".ssh", "known_hosts"))
	otherHost := knownHostLine(other)
	os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), append(data, []byte(otherHost+strings.SplitN(string(data), " ", 2)[1])...), 0o600)
	_, err = Connect(other, NewLogger("OTHER"))

	if err == nil || !strings.Contains(err.Error(), "MISMATCH") {
		t.Errorf("expected host key mismatch, got %v", err)
	}
}

/*
KnownHostLine returns the known_hosts host field for a server followed by a space.

Parameters:
- server: Server entry.

Returns:
- Host field with trailing space.
 */
func knownHostLine(server *Server) string {
	return "[" + server.IP + "]:" + strconv.Itoa(server.Port) + " "
}

/*
TestLineEdits runs addline, removeline and replaceline tasks against the test server.

Parameters:
- t: Test context.
 */
func TestLineEdits(t *testing.T) {
	work := t.TempDir()
	t.Setenv("HOME", filepath.Join(work, "home"))
	file := filepath.Join(work, "test.txt")
	os.WriteFile(file, []byte("A=1\nLOG_STATUS=0\nkeep $HOME 'q' \\n\nB=2 # end\nLOG_STATUS=5"), 0o640)
	os.WriteFile(filepath.Join(work, "empty.txt"), nil, 0o644)

	server := newTestServer(t, startTestServer(t))
	tasks := []Task{
		{Command: CommandShell, Execute: "cd " + work},
		{Command: CommandAddLine, File: "test.txt", Text: `NEW='x' "$y" \t & /|`},
		{Command: CommandReplaceLine, File: file, CheckType: "prefix", CheckValue: "LOG_STATUS=", Text: "LOG_STATUS=10 & \\1 /"},
		{Command: CommandRemoveLine, File: file, CheckType: "exact", CheckValue: "A=1"},
		{Command: CommandRemoveLine, File: file, CheckType: "suffix", CheckValue: "# end"},
		{Command: CommandReplaceLine, File: file, CheckType: "contains", CheckValue: "$HOME 'q' \\n", Text: "kept"},
		{Command: CommandRemoveLine, File: file, CheckType: "exact", CheckValue: "not there"},
		{Command: CommandAddLine, File: file, Text: "kept"},
		{Command: CommandAddLine, File: "empty.txt", Text: "first"},
		{Command: CommandAddLine, File: "empty.txt", Text: "first"},
	}
	config := &Config{Servers: []Server{*server}, Tasks: tasks}

	for i := range config.Tasks {
		err := config.Tasks[i].prepare(i + 1)

		if err != nil {
			t.Fatal(err)
		}
	}

	var stop atomic.Bool
	err := runServer(config, &config.Servers[0], &stop)

	if err != nil {
		t.Fatal(err)
	}

	expected := map[string]string{
		file:                             "LOG_STATUS=10 & \\1 /\nkept\nLOG_STATUS=5\nNEW='x' \"$y\" \\t & /|\n",
		filepath.Join(work, "empty.txt"): "first\n",
	}

	for path, content := range expected {
		data, err := os.ReadFile(path)

		if err != nil || string(data) != content {
			t.Errorf("%s: got %q, %v; want %q", path, data, err, content)
		}
	}

	info, err := os.Stat(file)

	if err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("edited file mode changed: %v %v", info.Mode(), err)
	}

	connection, err := Connect(server, NewLogger("TEST"))

	if err != nil {
		t.Fatal(err)
	}

	defer connection.Close()

	missing := filepath.Join(work, "missing.txt")
	failing := []Task{
		{Command: CommandRemoveLine, File: missing, CheckType: CheckExact, CheckValue: "x"},
		{Command: CommandReplaceLine, File: missing, CheckType: CheckExact, CheckValue: "x", Text: "y"},
		{Command: CommandAddLine, File: missing, Text: "y"},
	}

	for i := range failing {
		err = connection.RunTask(&failing[i])

		if err == nil {
			t.Errorf("%s of a missing file succeeded", failing[i].Command)
		}
	}

	_, err = os.Stat(missing)

	if err == nil {
		t.Error("addline created a missing file")
	}

	invalid := []Task{
		{Command: CommandAddLine, File: file},
		{Command: CommandAddLine, Text: "x"},
		{Command: CommandRemoveLine, File: file, CheckValue: "x"},
		{Command: CommandRemoveLine, File: file, CheckType: "regex", CheckValue: "x"},
		{Command: CommandRemoveLine, File: file, CheckType: CheckPrefix},
		{Command: CommandReplaceLine, File: file, CheckType: CheckPrefix, CheckValue: "x"},
		{Command: CommandAddLine, File: file, Text: "two\nlines"},
	}

	for i := range invalid {
		err = invalid[i].prepare(i + 1)

		if err == nil {
			t.Errorf("invalid task %+v accepted", invalid[i])
		}
	}
}
