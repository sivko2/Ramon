# Ramon the Deployer (ramdep)

**Ramon the Deployer** (`ramdep`) is a small command-line tool that helps developers in small companies deploy
new versions of services to Linux servers (mainly Debian) and manage them remotely.

You describe your servers and an ordered list of tasks in a YAML file (the *TODO file*). ramdep connects over SSH
and runs the tasks on every server: it uploads files, downloads files, runs shell commands and edits remote text files.

It runs on Windows, macOS and Linux as a single standalone executable.

Current version: **1.1.0** (`ramdep -v` prints it).

---

## Contents

- [Building](#building)
- [Usage](#usage)
- [TODO file](#todo-file)
  - [Servers](#servers)
  - [Tasks](#tasks)
  - [Complete example](#complete-example)
- [How it works](#how-it-works)
- [Output and exit code](#output-and-exit-code)
- [Server requirements](#server-requirements)
- [Development](#development)

---

## Building

You need [Go](https://go.dev/dl/) 1.26 or newer.

With `make` installed, missing libraries are downloaded automatically:

```
make              # Install missing libraries, vet and build ramdep
make test         # Run the tests (Linux / macOS)
make install      # Install ramdep into the Go bin directory
make release      # Build for Linux, macOS and Windows into dist/
make clean        # Remove built files
make help         # List all targets
```

Without `make`:

```
go build -o ramdep .          # Linux / macOS
go build -o ramdep.exe .      # Windows
```

To build for another OS, set `GOOS` (and `GOARCH` if needed):

```
GOOS=linux  GOARCH=amd64 go build -o ramdep .
GOOS=darwin GOARCH=arm64 go build -o ramdep .
GOOS=windows             go build -o ramdep.exe .
```

---

## Usage

```
ramdep [-t <yaml file>] [-p] [-v]
```

| Argument | Description |
|----------|-------------|
| `-t <yaml file>` | Uses this TODO file. Default: `ramdep.yaml` in the current directory. |
| `-p` | Runs all servers in parallel. Each server still runs its own tasks one after another. |
| `-v` | Prints the version and exits. |
| `-h` | Prints help. |

Without `-p`, ramdep finishes all tasks on the first server before it starts on the next one:

```
Sequential:  SERVER 1: Task 1 -> ... -> Task M  ->  SERVER 2: Task 1 -> ... -> Task M  ->  ...

Parallel:    SERVER 1: Task 1 -> Task 2 -> ... -> Task M
             SERVER 2: Task 1 -> Task 2 -> ... -> Task M
             ...
```

---

## TODO file

The TODO file has two parts: **servers** and **tasks**.
See [ramdep.example.yaml](ramdep.example.yaml) for a ready-to-copy example.

### Servers

```yaml
server:
    - name: WEB-1             # Name shown in the output (default: ip)
      ip: 192.168.1.9         # IP address or host name (required)
      port: 2222              # SSH port (optional, default: 22)
      user: foo               # SSH user (required)
      pwd: foo123             # SSH password (optional when the global pwd is set)
      sudopwd: root123        # Sudo password (optional, default: pwd)
    - name: WEB-2
      ip: 192.168.1.10
      user: foo               # No pwd: the global pwd below is used

pwd: pipi123                  # Global password for servers without pwd
```

The list can be called `server` or `servers`.

### Tasks

Tasks run in the order you write them, from top to bottom. Each task has a `name` and a `command`,
which is `upload`, `download`, `shell`, `addline`, `removeline` or `replaceline`.

#### Upload (PC → server)

```yaml
tasks:
    - name: Update app
      command: upload
      source: build/myapp         # Local file or directory, relative to the working directory
      destination: /opt/myapp/    # Remote directory or file (absolute path)
      mode: "0755"                # Optional octal file mode
```

- Directories are copied recursively.
- If `destination` is an existing directory, the file goes inside it. Otherwise the file is saved under that name.
- File modes:
  - With `mode`, every uploaded file gets that mode, including files that already exist on the server.
  - Without `mode` on Linux and macOS, the local file mode is kept.
  - Without `mode` on Windows, new files get `0755`, so uploaded programs can run. Windows has no Linux file modes.
  - Without `mode`, files that already exist on the server keep their current mode.

#### Download (server → PC)

```yaml
    - name: Get logs
      command: download
      source: /var/log/myapp/*.log    # Remote file or directory; glob patterns are allowed
      destination: logs/{server}/     # Local directory or file, relative to the working directory
```

- Directories are copied recursively.
- If `destination` ends with `/` or is an existing directory, files are saved inside it, and the directory is created when needed.
  Otherwise `destination` is the name of the saved file.
- The task fails if nothing was downloaded.

#### Shell (run a command on the server)

```yaml
    - name: Restart service
      command: shell
      sudo: true                      # Optional, default: false
      execute: systemctl restart myservice
```

- The command's **exit code** decides the result: **0 means OK** and **any other value is an error**.
  To let a command fail without stopping the deployment, add `|| true`, e.g. `execute: systemctl stop old || true`.
- All shell tasks on a server run in **one remote shell that stays open**, so a `cd` or a variable set in one task still applies in the next:
  ```yaml
      - name: Go to app dir
        command: shell
        execute: cd /opt/myapp
      - name: List it
        command: shell
        execute: ls -l          # Runs in /opt/myapp
  ```
- With `sudo: true`, the sudo password (`sudopwd`) is entered automatically. It never appears in the remote process list.
- Commands run without a terminal and can't read input. Interactive commands (editors, prompts) are not supported.
- `/usr/sbin` and `/sbin` are added to `PATH`.

#### Addline, removeline, replaceline (edit a remote text file)

```yaml
    - name: Enable logging
      command: addline
      file: /etc/myapp/app.conf       # Remote text file
      text: LOG_STATUS=1              # Line added at the end of the file (skipped if already there)
      sudo: true                      # Optional, default: false

    - name: Drop old setting
      command: removeline
      file: /etc/myapp/app.conf
      checktype: prefix               # exact, prefix, suffix or contains
      checkvalue: OLD_SETTING=

    - name: Change log level
      command: replaceline
      file: /etc/myapp/app.conf
      checktype: prefix
      checkvalue: LOG_STATUS=
      text: LOG_STATUS=10             # Replaces the first matching line
```

- `checktype` decides which lines match `checkvalue`:
  - `exact`: the whole line equals `checkvalue`.
  - `prefix`: the line starts with `checkvalue`.
  - `suffix`: the line ends with `checkvalue`.
  - `contains`: the line contains `checkvalue`.
- `removeline` and `replaceline` change only the **first** matching line. The number of changed lines (0 or 1) is printed.
  If no line matches, the file stays as it is and the task still succeeds.
- `addline` skips the line if the file already contains exactly the same line, so running it again changes nothing.
  If the file doesn't end with a newline, one is added first.
- `text` and `checkvalue` must be a single line.
- Values are used as plain text. Characters like `$`, `\`, `/`, `&`, `*` and quotes have no special meaning.
- The file keeps its owner and mode. All three tasks fail if the file doesn't exist; `addline` never creates a file.
- These tasks run in the same remote shell as shell tasks, so a relative `file` is relative to the last `cd`.
- With `sudo: true`, the file is edited as root (e.g. for files in `/etc`).
- The server needs `awk`, `grep`, `mktemp` and `tail`. Debian installs them by default.

#### The `{server}` placeholder

In `source` and `destination`, `{server}` is replaced by the server name. For example, `logs/{server}/` keeps the logs of each server in its own directory.

### Complete example

```yaml
server:
    - name: TEST
      ip: 192.168.1.2
      user: foo
      pwd: foo123

tasks:
    - name: Step 1 - STOP SERVICE
      command: shell
      sudo: true
      execute: systemctl stop myservice
    - name: Step 2 - UPDATE APP
      command: upload
      source: myapp
      destination: /home/foo/my
    - name: Step 3 - START SERVICE
      command: shell
      sudo: true
      execute: systemctl start myservice
    - name: Step 4 - GET LOG
      command: download
      source: /home/foo/my/app.log
      destination: ./
```

---

## How it works

- **Connection**: ramdep logs in with a password, using password or keyboard-interactive authentication.
  One SSH connection per server is used for all its tasks and is closed when the run ends. Keepalive messages keep the connection open during long tasks.
- **Server keys**: the server's host key is received during the SSH handshake. The first time a server is contacted,
  its key is accepted and saved to `~/.ssh/known_hosts`. Later connections check against the saved key. If the key has changed,
  ramdep stops and warns about a possible man-in-the-middle attack. If a server was really reinstalled, delete its old line from `known_hosts`.
  (`ssh-copy-id` is not used. It installs *your* public key on the server and does not help with getting the server key.)
- **Copying** uses the SCP protocol through the server's `scp` program.
- **Shell tasks** run in one remote `bash` (or `sh` if bash is missing). After each command, ramdep waits for a hidden marker,
  which acts as the prompt, and reads the command's exit code from it. A command with a syntax error fails cleanly instead of blocking the shell.
- **Errors**: the first failing task stops the application and the error is printed.
  - In sequential mode, the remaining servers are skipped.
  - In parallel mode, the other servers finish the task they are running, then stop.
- **Validation**: the TODO file is checked completely before anything is run. Unknown keys (typos), missing values
  and missing local upload files are reported straight away.

---

## Output and exit code

Every line starts with the server name, so parallel output stays readable:

```
[TEST] Connecting to foo@192.168.1.2:22 ...
[TEST] Connected
[TEST] === Task 1/3: Step 1 - STOP SERVICE [shell] ===
[TEST] $ sudo systemctl stop myservice
[TEST] Task 1/3 done in 412ms
[TEST] === Task 2/3: Step 2 - UPDATE APP [upload] ===
[TEST] Uploading myapp -> /home/foo/my
[TEST] Uploaded myapp (8421376 bytes)
...
[TEST]   | output of remote commands is indented like this

SUMMARY:
  TEST                 OK
Finished in 3.1s, 1 of 1 server(s) succeeded
```

ramdep exits with **0** when all servers succeeded and **1** when anything failed (**2** for wrong arguments).

---

## Server requirements

- An SSH server with password authentication enabled (`PasswordAuthentication yes` or keyboard-interactive).
- The `scp` program, which Debian installs together with `openssh-server`.
- `sudo` for tasks with `sudo: true`.
- `awk`, `grep`, `mktemp` and `tail` for `addline`, `removeline` and `replaceline` (installed by default on Debian).

---

## Development

| File | Purpose |
|------|---------|
| `main.go` | Command-line arguments and summary |
| `config.go` | Reading and checking the TODO file |
| `runner.go` | Sequential and parallel runs |
| `connection.go` | SSH connection and running tasks |
| `knownhosts.go` | Checking and saving server keys |
| `shell.go` | The remote shell that stays open, and sudo |
| `scp.go` | SCP upload and download |
| `lineedit.go` | Commands for addline, removeline and replaceline |
| `logger.go` | Output with server names |

Tests (Linux/macOS) start an in-process SSH server and run shell, upload, download and line edit tasks against it:

```
go test ./...
```

Coding standards are described in [CLAUDE.md](CLAUDE.md).
