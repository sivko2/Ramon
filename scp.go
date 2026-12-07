package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// scpWindowsFileMode is the remote mode of uploaded files when the PC cannot provide one (Windows).
const scpWindowsFileMode os.FileMode = 0o755

// scpWindowsDirMode is the remote mode of uploaded directories when the PC cannot provide one (Windows).
const scpWindowsDirMode os.FileMode = 0o755

// scpTransfer is one running remote scp process.
type scpTransfer struct {
	// session is the SSH session running scp.
	session *ssh.Session
	// writer sends protocol data to the remote scp.
	writer io.WriteCloser
	// reader receives protocol data from the remote scp.
	reader *bufio.Reader
	// stderr collects the remote scp error output.
	stderr bytes.Buffer
}

/*
Upload copies a local file or directory to the server via the SCP protocol.

Parameters:
- client: Connected SSH client.
- source: Local file or directory, relative to the working directory.
- destination: Remote destination directory or file.
- mode: Remote mode for uploaded files, 0 to derive it from the local file.
- logger: Logger of the server.

Returns:
- Error when the copy fails.
 */
func Upload(client *ssh.Client, source string, destination string, mode os.FileMode, logger *Logger) error {
	absolute, err := filepath.Abs(source)

	if err != nil {
		return err
	}

	info, err := os.Stat(absolute)

	if err != nil {
		return err
	}

	flags := "-t"

	if info.IsDir() {
		flags = "-r -t"
	}

	if mode != 0 {
		// With -p the remote scp applies the mode also to already existing files.
		flags = "-p " + flags
	}

	logger.Info("Uploading %s -> %s", source, destination)
	transfer, err := startScp(client, "scp "+flags+" "+remotePathArgument(destination, false))

	if err != nil {
		return err
	}

	err = transfer.readAck()

	if err == nil && info.IsDir() {
		err = transfer.sendDirectory(absolute, info, mode, logger)
	} else if err == nil {
		err = transfer.sendFile(absolute, info, mode, logger)
	}

	return transfer.finish(err)
}

/*
Download copies a remote file or directory (glob patterns allowed) to the PC via the SCP protocol.

Parameters:
- client: Connected SSH client.
- source: Remote file or directory.
- destination: Local destination directory or file, relative to the working directory.
- logger: Logger of the server.

Returns:
- Error when the copy fails or nothing was copied.
 */
func Download(client *ssh.Client, source string, destination string, logger *Logger) error {
	logger.Info("Downloading %s -> %s", source, destination)
	transfer, err := startScp(client, "scp -r -f "+remotePathArgument(source, true))

	if err != nil {
		return err
	}

	received, err := transfer.receive(destination, logger)

	if err == nil && received == 0 {
		err = errors.New("no file was downloaded")
	}

	return transfer.finish(err)
}

/*
StartScp starts a remote scp process.

Parameters:
- client: Connected SSH client.
- command: Remote scp command line.

Returns:
- Running transfer.
- Error when the remote process cannot be started.
 */
func startScp(client *ssh.Client, command string) (*scpTransfer, error) {
	session, err := client.NewSession()

	if err != nil {
		return nil, err
	}

	transfer := &scpTransfer{session: session}
	session.Stderr = &transfer.stderr
	transfer.writer, err = session.StdinPipe()

	if err != nil {
		session.Close()

		return nil, err
	}

	stdout, err := session.StdoutPipe()

	if err != nil {
		session.Close()

		return nil, err
	}

	transfer.reader = bufio.NewReader(stdout)
	err = session.Start(command)

	if err != nil {
		session.Close()

		return nil, err
	}

	return transfer, nil
}

/*
Finish closes the transfer, waits for the remote scp and combines errors.

Parameters:
- transferErr: Error of the transfer itself, or nil.

Returns:
- Final error including the remote error output, or nil on success.
 */
func (transfer *scpTransfer) finish(transferErr error) error {
	transfer.writer.Close()
	waitErr := transfer.session.Wait()
	transfer.session.Close()
	err := transferErr

	if err == nil && waitErr != nil {
		err = fmt.Errorf("remote scp failed: %w", waitErr)
	}

	if err == nil {
		return nil
	}

	remoteMessage := strings.TrimSpace(transfer.stderr.String())

	if remoteMessage != "" {
		return fmt.Errorf("%w (remote: %s)", err, remoteMessage)
	}

	return err
}

/*
ReadAck reads one SCP acknowledgement.

Returns:
- Error when the remote side reported an error or the stream failed.
 */
func (transfer *scpTransfer) readAck() error {
	code, err := transfer.reader.ReadByte()

	if err != nil {
		return fmt.Errorf("scp protocol: %w", err)
	}

	if code == 0 {
		return nil
	}

	message, _ := transfer.reader.ReadString('\n')

	return fmt.Errorf("remote scp: %s", strings.TrimSpace(message))
}

/*
WriteAck sends one positive SCP acknowledgement.

Returns:
- Error when writing fails.
 */
func (transfer *scpTransfer) writeAck() error {
	_, err := transfer.writer.Write([]byte{0})

	return err
}

/*
LocalMode returns the remote mode for a local file or directory.

Parameters:
- info: Local file information.
- override: Mode set in the task, 0 when not set (applies to files only).

Returns:
- Permission bits to send.
 */
func localMode(info os.FileInfo, override os.FileMode) os.FileMode {
	if info.IsDir() && runtime.GOOS == "windows" {
		return scpWindowsDirMode
	}

	if info.IsDir() {
		return info.Mode().Perm()
	}

	if override != 0 {
		return override
	}

	if runtime.GOOS == "windows" {
		return scpWindowsFileMode
	}

	return info.Mode().Perm()
}

/*
SendFile sends one local file.

Parameters:
- path: Local file path.
- info: Local file information.
- mode: Mode set in the task, 0 when not set.
- logger: Logger of the server.

Returns:
- Error when sending fails.
 */
func (transfer *scpTransfer) sendFile(path string, info os.FileInfo, mode os.FileMode, logger *Logger) error {
	file, err := os.Open(path)

	if err != nil {
		return err
	}

	defer file.Close()
	_, err = fmt.Fprintf(transfer.writer, "C%04o %d %s\n", localMode(info, mode), info.Size(), filepath.Base(path))

	if err != nil {
		return err
	}

	err = transfer.readAck()

	if err != nil {
		return err
	}

	_, err = io.CopyN(transfer.writer, file, info.Size())

	if err != nil {
		return fmt.Errorf("cannot send %s: %w", path, err)
	}

	err = transfer.writeAck()

	if err != nil {
		return err
	}

	err = transfer.readAck()

	if err != nil {
		return err
	}

	logger.Info("Uploaded %s (%d bytes)", filepath.Base(path), info.Size())

	return nil
}

/*
SendDirectory sends a local directory recursively.

Parameters:
- path: Local directory path.
- info: Local directory information.
- mode: Mode set in the task for files, 0 when not set.
- logger: Logger of the server.

Returns:
- Error when sending fails.
 */
func (transfer *scpTransfer) sendDirectory(path string, info os.FileInfo, mode os.FileMode, logger *Logger) error {
	_, err := fmt.Fprintf(transfer.writer, "D%04o 0 %s\n", localMode(info, 0), filepath.Base(path))

	if err != nil {
		return err
	}

	err = transfer.readAck()

	if err != nil {
		return err
	}

	entries, err := os.ReadDir(path)

	if err != nil {
		return err
	}

	for _, entry := range entries {
		entryPath := filepath.Join(path, entry.Name())
		entryInfo, err := os.Stat(entryPath)

		if err != nil {
			return err
		}

		if entryInfo.IsDir() {
			err = transfer.sendDirectory(entryPath, entryInfo, mode, logger)
		} else if entryInfo.Mode().IsRegular() {
			err = transfer.sendFile(entryPath, entryInfo, mode, logger)
		} else {
			logger.Info("Skipping special file %s", entryPath)
		}

		if err != nil {
			return err
		}
	}

	_, err = io.WriteString(transfer.writer, "E\n")

	if err != nil {
		return err
	}

	return transfer.readAck()
}

/*
Receive acts as the SCP sink and stores everything the remote scp sends.

Parameters:
- destination: Local destination directory or file.
- logger: Logger of the server.

Returns:
- Number of received files.
- Error when receiving or storing fails.
 */
func (transfer *scpTransfer) receive(destination string, logger *Logger) (int, error) {
	targetIsDirectory := isDirectoryTarget(destination)

	if targetIsDirectory {
		err := os.MkdirAll(destination, 0o755)

		if err != nil {
			return 0, err
		}
	}

	var directories []string
	received := 0
	err := transfer.writeAck()

	if err != nil {
		return 0, err
	}

	for {
		kind, err := transfer.reader.ReadByte()

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return received, err
		}

		line, err := transfer.reader.ReadString('\n')

		if err != nil {
			return received, fmt.Errorf("scp protocol: %w", err)
		}

		line = strings.TrimSuffix(line, "\n")

		switch kind {
		case 1:
			logger.Error("remote scp: %s", line)

		case 2:
			return received, fmt.Errorf("remote scp: %s", line)

		case 'T':
			err = transfer.writeAck()

		case 'E':
			if len(directories) == 0 {
				return received, errors.New("scp protocol: unexpected end of directory")
			}

			directories = directories[:len(directories)-1]
			err = transfer.writeAck()

		case 'C', 'D':
			mode, size, name, parseErr := parseScpHeader(line)

			if parseErr != nil {
				return received, parseErr
			}

			target := destination

			if len(directories) > 0 {
				target = filepath.Join(directories[len(directories)-1], name)
			} else if targetIsDirectory {
				target = filepath.Join(destination, name)
			}

			if kind == 'D' {
				err = os.MkdirAll(target, mode|0o700)
				directories = append(directories, target)

				if err == nil {
					err = transfer.writeAck()
				}
			} else {
				err = transfer.receiveFile(target, mode, size)
				received++

				if err == nil {
					logger.Info("Downloaded %s (%d bytes)", target, size)
				}
			}

		default:
			return received, fmt.Errorf("scp protocol: unexpected message %q", string(kind)+line)
		}

		if err != nil {
			return received, err
		}
	}

	return received, nil
}

/*
ReceiveFile stores one file sent by the remote scp.

Parameters:
- target: Local file path.
- mode: File mode sent by the server.
- size: File size in bytes.

Returns:
- Error when receiving or writing fails.
 */
func (transfer *scpTransfer) receiveFile(target string, mode os.FileMode, size int64) error {
	file, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode|0o600)

	if err != nil {
		return err
	}

	err = transfer.writeAck()

	if err == nil {
		_, err = io.CopyN(file, transfer.reader, size)
	}

	closeErr := file.Close()

	if err != nil {
		return fmt.Errorf("cannot receive %s: %w", target, err)
	}

	if closeErr != nil {
		return closeErr
	}

	err = transfer.readAck()

	if err != nil {
		return err
	}

	return transfer.writeAck()
}

/*
ParseScpHeader parses the "mode size name" part of a C or D message.

Parameters:
- line: Message without the leading type character.

Returns:
- Permission bits.
- Size in bytes.
- Validated file name.
- Error when the message is invalid or the name is unsafe.
 */
func parseScpHeader(line string) (os.FileMode, int64, string, error) {
	parts := strings.SplitN(line, " ", 3)

	if len(parts) != 3 {
		return 0, 0, "", fmt.Errorf("scp protocol: invalid header %q", line)
	}

	mode, err := strconv.ParseUint(parts[0], 8, 32)

	if err != nil {
		return 0, 0, "", fmt.Errorf("scp protocol: invalid mode in %q", line)
	}

	size, err := strconv.ParseInt(parts[1], 10, 64)

	if err != nil || size < 0 {
		return 0, 0, "", fmt.Errorf("scp protocol: invalid size in %q", line)
	}

	name := parts[2]

	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return 0, 0, "", fmt.Errorf("scp protocol: unsafe file name %q", name)
	}

	return os.FileMode(mode).Perm(), size, name, nil
}

/*
IsDirectoryTarget tells whether a local download destination is a directory.

Parameters:
- destination: Local destination path.

Returns:
- True when the path ends with a separator or is an existing directory.
 */
func isDirectoryTarget(destination string) bool {
	if strings.HasSuffix(destination, "/") || strings.HasSuffix(destination, `\`) {
		return true
	}

	info, err := os.Stat(destination)

	return err == nil && info.IsDir()
}

/*
RemotePathArgument escapes a remote path for the remote shell. A leading "~/"
stays expandable and glob characters can optionally stay active.

Parameters:
- path: Remote path.
- allowGlob: Keep *, ? and [ ] unescaped.

Returns:
- Escaped path usable as one shell argument.
 */
func remotePathArgument(path string, allowGlob bool) string {
	var builder strings.Builder

	if strings.HasPrefix(path, "~/") {
		builder.WriteString("~/")
		path = path[2:]
	}

	for _, char := range path {
		isSafe := char == '/' || char == '.' || char == '-' || char == '_' ||
			(char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9')
		isGlob := allowGlob && strings.ContainsRune("*?[]", char)

		if !isSafe && !isGlob {
			builder.WriteRune('\\')
		}

		builder.WriteRune(char)
	}

	return builder.String()
}
