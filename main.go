// Ramon the Deployer (ramdep) deploys and remotely manages services on Linux
// servers by running upload, download and shell tasks over SSH/SCP.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"
)

// appVersion is the application version.
const appVersion = "1.0.0"

// defaultTodoFile is the TODO file used when -t is not given.
const defaultTodoFile = "ramdep.yaml"

/*
Main runs the application and exits with its status code.
 */
func main() {
	os.Exit(run())
}

/*
Run parses arguments, loads the TODO file and executes all tasks.

Returns:
- Process exit code (0 on success).
 */
func run() int {
	todoFile := flag.String("t", defaultTodoFile, "TODO YAML file with servers and tasks")
	parallel := flag.Bool("p", false, "run tasks on all servers in parallel (tasks of one server stay sequential)")
	version := flag.Bool("v", false, "print version and exit")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Ramon the Deployer %s\n\nUsage: ramdep [-t <yaml file>] [-p]\n\n", appVersion)
		flag.PrintDefaults()
	}
	flag.Parse()

	if *version {
		fmt.Println("ramdep", appVersion)

		return 0
	}

	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "ERROR: unexpected argument %q\n\n", flag.Arg(0))
		flag.Usage()

		return 2
	}

	config, err := LoadConfig(*todoFile)

	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: %v\n", err)

		return 1
	}

	mode := "sequential"

	if *parallel {
		mode = "parallel"
	}

	fmt.Printf("Ramon the Deployer %s: %s, %d server(s), %d task(s), %s mode\n",
		appVersion, *todoFile, len(config.Servers), len(config.Tasks), mode)
	start := time.Now()
	var results []ServerResult

	if *parallel {
		results = RunParallel(config)
	} else {
		results = RunSequential(config)
	}

	return printSummary(results, time.Since(start))
}

/*
PrintSummary prints the result of every server.

Parameters:
- results: Results of all servers.
- elapsed: Total run time.

Returns:
- Process exit code (0 when all servers succeeded).
 */
func printSummary(results []ServerResult, elapsed time.Duration) int {
	failed := 0
	fmt.Println()
	fmt.Println("SUMMARY:")

	for _, result := range results {
		status := "OK"

		if result.Skipped {
			status = "SKIPPED"
			failed++
		} else if result.Err != nil {
			status = "FAILED: " + result.Err.Error()
			failed++
		}

		fmt.Printf("  %-20s %s\n", result.Server.Name, status)
	}

	fmt.Printf("Finished in %s, %d of %d server(s) succeeded\n",
		elapsed.Round(time.Millisecond), len(results)-failed, len(results))

	if failed > 0 {
		return 1
	}

	return 0
}
