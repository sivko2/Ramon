package main

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// errStopped reports that a server stopped early because another server failed.
var errStopped = errors.New("stopped because another server failed")

// ServerResult is the outcome of running all tasks on one server.
type ServerResult struct {
	// Server is the processed server.
	Server *Server
	// Err is nil on success.
	Err error
	// Skipped is true when the server was never started.
	Skipped bool
}

/*
RunSequential runs all tasks server by server and stops at the first error.

Parameters:
- config: Loaded configuration.

Returns:
- Result for every server.
 */
func RunSequential(config *Config) []ServerResult {
	var stop atomic.Bool
	results := make([]ServerResult, len(config.Servers))

	for i := range config.Servers {
		server := &config.Servers[i]
		results[i].Server = server

		if stop.Load() {
			results[i].Skipped = true

			continue
		}

		results[i].Err = runServer(config, server, &stop)

		if results[i].Err != nil {
			stop.Store(true)
		}
	}

	return results
}

/*
RunParallel runs tasks on all servers at the same time; tasks of one server stay sequential.
When a server fails, the others stop after their current task.

Parameters:
- config: Loaded configuration.

Returns:
- Result for every server.
 */
func RunParallel(config *Config) []ServerResult {
	var stop atomic.Bool
	var group sync.WaitGroup
	results := make([]ServerResult, len(config.Servers))

	for i := range config.Servers {
		results[i].Server = &config.Servers[i]
		group.Add(1)

		go func(result *ServerResult) {
			defer group.Done()

			result.Err = runServer(config, result.Server, &stop)

			if result.Err != nil && !errors.Is(result.Err, errStopped) {
				stop.Store(true)
			}
		}(&results[i])
	}

	group.Wait()

	return results
}

/*
RunServer connects to one server and runs all tasks on it.

Parameters:
- config: Loaded configuration.
- server: Server to process.
- stop: Set when another server failed; checked before every task.

Returns:
- Error of the failed task or connection, errStopped, or nil.
 */
func runServer(config *Config, server *Server, stop *atomic.Bool) error {
	logger := NewLogger(server.Name)
	logger.Info("Connecting to %s@%s ...", server.User, server.Address())
	connection, err := Connect(server, logger)

	if err != nil {
		err = fmt.Errorf("cannot connect to %s: %w", server.Address(), err)
		logger.Error("%v", err)

		return err
	}

	defer connection.Close()
	logger.Info("Connected")
	total := len(config.Tasks)

	for i := range config.Tasks {
		task := &config.Tasks[i]

		if stop.Load() {
			logger.Error("%v", errStopped)

			return errStopped
		}

		logger.Info("=== Task %d/%d: %s [%s] ===", i+1, total, task.Name, task.Command)
		start := time.Now()
		err = connection.RunTask(task)

		if err != nil {
			err = fmt.Errorf("task %d/%d %q failed: %w", i+1, total, task.Name, err)
			logger.Error("%v", err)

			return err
		}

		logger.Info("Task %d/%d done in %s", i+1, total, time.Since(start).Round(time.Millisecond))
	}

	logger.Info("All %d task(s) done", total)

	return nil
}
