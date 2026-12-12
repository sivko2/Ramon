package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// CommandUpload is the task command type for copying from PC to server.
const CommandUpload = "upload"

// CommandDownload is the task command type for copying from server to PC.
const CommandDownload = "download"

// CommandShell is the task command type for remote shell execution.
const CommandShell = "shell"

// CommandAddLine is the task command type for adding a line to a remote text file.
const CommandAddLine = "addline"

// CommandRemoveLine is the task command type for removing lines from a remote text file.
const CommandRemoveLine = "removeline"

// CommandReplaceLine is the task command type for replacing lines in a remote text file.
const CommandReplaceLine = "replaceline"

// commandList lists all task command types for error messages.
const commandList = "upload, download, shell, addline, removeline or replaceline"

// DefaultSSHPort is the SSH port used when a server has no port defined.
const DefaultSSHPort = 22

// ServerPlaceholder is replaced by the server name in task sources and destinations.
const ServerPlaceholder = "{server}"

// Server describes one remote server from the TODO file.
type Server struct {
	// Name is a human readable server name used in the output.
	Name string `yaml:"name"`
	// IP is the IP address or host name of the server.
	IP string `yaml:"ip"`
	// Port is the SSH port (default: 22).
	Port int `yaml:"port"`
	// User is the SSH login user name.
	User string `yaml:"user"`
	// Pwd is the SSH login password (falls back to the global password).
	Pwd string `yaml:"pwd"`
	// SudoPwd is the sudo password (falls back to Pwd).
	SudoPwd string `yaml:"sudopwd"`
}

// Task describes one remote task executed on every server.
type Task struct {
	// Name is a human readable task name used in the output.
	Name string `yaml:"name"`
	// Command is the task type: upload, download, shell, addline, removeline or replaceline.
	Command string `yaml:"command"`
	// Source is the source file or directory (upload and download only).
	Source string `yaml:"source"`
	// Destination is the destination file or directory (upload and download only).
	Destination string `yaml:"destination"`
	// Execute is the shell command line (shell only).
	Execute string `yaml:"execute"`
	// Sudo runs the command with sudo (shell, addline, removeline and replaceline only).
	Sudo bool `yaml:"sudo"`
	// File is the remote text file (addline, removeline and replaceline only).
	File string `yaml:"file"`
	// CheckType defines how lines are matched: exact, prefix, suffix or contains (removeline and replaceline only).
	CheckType string `yaml:"checktype"`
	// CheckValue is the value lines are matched against (removeline and replaceline only).
	CheckValue string `yaml:"checkvalue"`
	// Text is the line to add or the replacement line, a single line (addline and replaceline only).
	Text string `yaml:"text"`
	// Mode is an optional octal file mode for uploaded files, e.g. "0755" (upload only).
	Mode string `yaml:"mode"`

	// fileMode is the parsed Mode value (0 when not set).
	fileMode os.FileMode
}

// Config is the whole parsed TODO file.
type Config struct {
	// Server is the list of servers (key used in the documentation).
	Server []Server `yaml:"server"`
	// Servers is an accepted alias of the Server list.
	Servers []Server `yaml:"servers"`
	// Pwd is the global password used when a server has no password.
	Pwd string `yaml:"pwd"`
	// Tasks is the ordered list of tasks executed on every server.
	Tasks []Task `yaml:"tasks"`
}

/*
LoadConfig reads, parses and validates the TODO file.

Parameters:
- path: Path to the TODO YAML file.

Returns:
- Validated configuration with resolved passwords.
- Error when the file cannot be read, parsed or validated.
 */
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("cannot read TODO file %q: %w", path, err)
	}

	var config Config
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	err = decoder.Decode(&config)

	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("cannot parse TODO file %q: %w", path, err)
	}

	err = config.prepare()

	if err != nil {
		return nil, fmt.Errorf("invalid TODO file %q: %w", path, err)
	}

	return &config, nil
}

/*
Address returns the "host:port" address of the server.

Returns:
- Address usable for dialing.
 */
func (server *Server) Address() string {
	return net.JoinHostPort(server.IP, strconv.Itoa(server.Port))
}

/*
Prepare merges server lists, applies defaults and validates the configuration.

Returns:
- Error describing the first invalid value.
 */
func (config *Config) prepare() error {
	config.Servers = append(config.Server, config.Servers...)
	config.Server = nil

	if len(config.Servers) == 0 {
		return errors.New("no servers defined (use the 'server' list)")
	}

	if len(config.Tasks) == 0 {
		return errors.New("no tasks defined (use the 'tasks' list)")
	}

	for i := range config.Servers {
		err := config.Servers[i].prepare(i+1, config.Pwd)

		if err != nil {
			return err
		}
	}

	for i := range config.Tasks {
		err := config.Tasks[i].prepare(i + 1)

		if err != nil {
			return err
		}
	}

	return nil
}

/*
Prepare applies defaults to a server and validates it.

Parameters:
- index: One-based position of the server in the list.
- globalPwd: Global password used when the server has none.

Returns:
- Error describing an invalid or missing value.
 */
func (server *Server) prepare(index int, globalPwd string) error {
	server.Name = strings.TrimSpace(server.Name)
	server.IP = strings.TrimSpace(server.IP)
	server.User = strings.TrimSpace(server.User)

	if server.IP == "" {
		return fmt.Errorf("server #%d: 'ip' is missing", index)
	}

	if server.Name == "" {
		server.Name = server.IP
	}

	if server.User == "" {
		return fmt.Errorf("server %q: 'user' is missing", server.Name)
	}

	if server.Pwd == "" {
		server.Pwd = globalPwd
	}

	if server.Pwd == "" {
		return fmt.Errorf("server %q: 'pwd' is missing and no global 'pwd' is defined", server.Name)
	}

	if server.SudoPwd == "" {
		server.SudoPwd = server.Pwd
	}

	if server.Port == 0 {
		server.Port = DefaultSSHPort
	}

	if server.Port < 0 || server.Port > 65535 {
		return fmt.Errorf("server %q: invalid 'port' %d", server.Name, server.Port)
	}

	return nil
}

/*
Prepare applies defaults to a task and validates it.

Parameters:
- index: One-based position of the task in the list.

Returns:
- Error describing an invalid or missing value.
 */
func (task *Task) prepare(index int) error {
	task.Name = strings.TrimSpace(task.Name)
	task.Command = strings.ToLower(strings.TrimSpace(task.Command))

	if task.Name == "" {
		task.Name = fmt.Sprintf("Task %d", index)
	}

	switch task.Command {
	case CommandUpload, CommandDownload:
		if task.Source == "" {
			return fmt.Errorf("task %q: 'source' is missing", task.Name)
		}

		if task.Destination == "" {
			return fmt.Errorf("task %q: 'destination' is missing", task.Name)
		}

	case CommandShell:
		if strings.TrimSpace(task.Execute) == "" {
			return fmt.Errorf("task %q: 'execute' is missing", task.Name)
		}

	case CommandAddLine, CommandRemoveLine, CommandReplaceLine:
		err := task.prepareLineEdit()

		if err != nil {
			return err
		}

	case "":
		return fmt.Errorf("task %q: 'command' is missing (use %s)", task.Name, commandList)

	default:
		return fmt.Errorf("task %q: unknown command %q (use %s)", task.Name, task.Command, commandList)
	}

	if task.Mode != "" {
		if task.Command != CommandUpload {
			return fmt.Errorf("task %q: 'mode' is allowed for upload only", task.Name)
		}

		mode, err := strconv.ParseUint(task.Mode, 8, 32)

		if err != nil || mode > 0o777 {
			return fmt.Errorf("task %q: invalid octal 'mode' %q (e.g. \"0755\")", task.Name, task.Mode)
		}

		task.fileMode = os.FileMode(mode)
	}

	if task.Command == CommandUpload && !strings.Contains(task.Source, ServerPlaceholder) {
		_, err := os.Stat(task.Source)

		if err != nil {
			return fmt.Errorf("task %q: upload source: %w", task.Name, err)
		}
	}

	return nil
}

/*
PrepareLineEdit validates an addline, removeline or replaceline task.

Returns:
- Error describing an invalid or missing value.
 */
func (task *Task) prepareLineEdit() error {
	task.File = strings.TrimSpace(task.File)
	task.CheckType = strings.ToLower(strings.TrimSpace(task.CheckType))

	if task.File == "" {
		return fmt.Errorf("task %q: 'file' is missing", task.Name)
	}

	if task.Command != CommandRemoveLine && task.Text == "" {
		return fmt.Errorf("task %q: 'text' is missing", task.Name)
	}

	if strings.ContainsAny(task.Text, "\r\n") || strings.ContainsAny(task.CheckValue, "\r\n") {
		return fmt.Errorf("task %q: 'text' and 'checkvalue' must be a single line", task.Name)
	}

	if task.Command == CommandAddLine {
		return nil
	}

	if task.CheckValue == "" {
		return fmt.Errorf("task %q: 'checkvalue' is missing", task.Name)
	}

	if task.CheckType == "" {
		return fmt.Errorf("task %q: 'checktype' is missing (use exact, prefix, suffix or contains)", task.Name)
	}

	if !isCheckType(task.CheckType) {
		return fmt.Errorf("task %q: unknown 'checktype' %q (use exact, prefix, suffix or contains)", task.Name, task.CheckType)
	}

	return nil
}
