package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// knownHostsMutex serializes reading and writing of the known_hosts file.
var knownHostsMutex sync.Mutex

// stringAddr is a net.Addr built from a plain "host:port" string.
type stringAddr string

/*
Network returns the network name of the address.

Returns:
- Always "tcp".
 */
func (address stringAddr) Network() string {
	return "tcp"
}

/*
String returns the address as "host:port".

Returns:
- Address text.
 */
func (address stringAddr) String() string {
	return string(address)
}

/*
KnownHostsPath returns the path of the user's known_hosts file.

Returns:
- Path to ~/.ssh/known_hosts.
- Error when the home directory cannot be determined.
 */
func knownHostsPath() (string, error) {
	home, err := os.UserHomeDir()

	if err != nil {
		return "", fmt.Errorf("cannot find home directory: %w", err)
	}

	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

/*
LoadKnownHosts makes sure the known_hosts file exists and parses it.
The caller must hold knownHostsMutex.

Returns:
- Path to the known_hosts file.
- Host key callback checking against the file.
- Error when the file cannot be created or parsed.
 */
func loadKnownHosts() (string, ssh.HostKeyCallback, error) {
	path, err := knownHostsPath()

	if err != nil {
		return "", nil, err
	}

	err = os.MkdirAll(filepath.Dir(path), 0o700)

	if err != nil {
		return "", nil, fmt.Errorf("cannot create %s: %w", filepath.Dir(path), err)
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)

	if err != nil {
		return "", nil, fmt.Errorf("cannot open %s: %w", path, err)
	}

	file.Close()
	callback, err := knownhosts.New(path)

	if err != nil {
		return "", nil, fmt.Errorf("cannot parse %s: %w", path, err)
	}

	return path, callback, nil
}

/*
KnownHostKeyAlgorithms lists host key algorithms matching keys already stored
for the address, so the server offers a key type that can be verified.

Parameters:
- address: Server address as "host:port".

Returns:
- Algorithms to prefer, or nil when the host is not known yet.
- Error when the known_hosts file cannot be used.
 */
func knownHostKeyAlgorithms(address string) ([]string, error) {
	knownHostsMutex.Lock()
	defer knownHostsMutex.Unlock()

	_, callback, err := loadKnownHosts()

	if err != nil {
		return nil, err
	}

	publicKey, _, err := ed25519.GenerateKey(rand.Reader)

	if err != nil {
		return nil, err
	}

	probeKey, err := ssh.NewPublicKey(publicKey)

	if err != nil {
		return nil, err
	}

	var keyErr *knownhosts.KeyError
	err = callback(address, stringAddr(address), probeKey)

	if !errors.As(err, &keyErr) {
		return nil, nil
	}

	var algorithms []string
	seen := map[string]bool{}

	for _, known := range keyErr.Want {
		for _, algorithm := range algorithmsForKeyType(known.Key.Type()) {
			if !seen[algorithm] {
				seen[algorithm] = true
				algorithms = append(algorithms, algorithm)
			}
		}
	}

	return algorithms, nil
}

/*
AlgorithmsForKeyType maps a public key type to host key algorithms.

Parameters:
- keyType: Key type as stored in known_hosts (e.g. "ssh-rsa").

Returns:
- Signature algorithms usable with the key type.
 */
func algorithmsForKeyType(keyType string) []string {
	if keyType == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}

	return []string{keyType}
}

/*
VerifyHostKey checks the server host key against known_hosts. An unknown host
key is accepted and stored for the next time; a changed key is rejected.

Parameters:
- hostname: Address used for dialing.
- remote: Remote network address.
- key: Host key presented by the server.
- logger: Logger used to report a newly stored key.

Returns:
- Error when the key does not match the stored one or cannot be stored.
 */
func verifyHostKey(hostname string, remote net.Addr, key ssh.PublicKey, logger *Logger) error {
	knownHostsMutex.Lock()
	defer knownHostsMutex.Unlock()

	path, callback, err := loadKnownHosts()

	if err != nil {
		return err
	}

	err = callback(hostname, remote, key)

	if err == nil {
		return nil
	}

	var keyErr *knownhosts.KeyError

	if !errors.As(err, &keyErr) {
		return err
	}

	if len(keyErr.Want) > 0 {
		return fmt.Errorf("HOST KEY MISMATCH for %s (fingerprint %s); possible man-in-the-middle attack - "+
			"if the server was reinstalled, remove its old key from %s:%d",
			hostname, ssh.FingerprintSHA256(key), keyErr.Want[0].Filename, keyErr.Want[0].Line)
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)

	if err != nil {
		return fmt.Errorf("cannot store host key to %s: %w", path, err)
	}

	defer file.Close()
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key) + "\n"
	content, err := os.ReadFile(path)

	if err == nil && len(content) > 0 && content[len(content)-1] != '\n' {
		line = "\n" + line
	}

	_, err = file.WriteString(line)

	if err != nil {
		return fmt.Errorf("cannot store host key to %s: %w", path, err)
	}

	logger.Info("New host key %s %s stored to %s", key.Type(), ssh.FingerprintSHA256(key), path)

	return nil
}
