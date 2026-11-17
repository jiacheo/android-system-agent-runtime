//go:build linux

// sard: System Agent Runtime daemon.
//
// One root service (started by init) hosts every registered Agent's environment, independently of the Agent
// app's UI and process. Apps talk to it over /dev/socket/sard; the system-owned SAR app (uid 1000) holds the
// consent, management, viewer and takeover UI and relays package events; inside an environment, the `sar` CLI
// (this same binary) talks to a per-environment socket at /run/sar/sar.sock.
//
//	sard daemon           run the service (init)
//	sar <command> ...     contract client inside an environment (argv[0] = sar, or `sard cli ...`)
//	sard version
package main

import (
	"fmt"
	"os"
	"path/filepath"
)

var Version = "1.1.0" // set at build time for updates: -ldflags "-X main.Version=..."
const ContractVersion = "1.0"

func main() {
	name := filepath.Base(os.Args[0])
	if name == "sar" {
		os.Exit(cliMain(os.Args[1:]))
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sard daemon | sard cli ... | sard version")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "daemon":
		daemonMain()
	case "cli":
		os.Exit(cliMain(os.Args[2:]))
	case "version":
		fmt.Printf("sard %s contract %s\n", Version, ContractVersion)
	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1])
		os.Exit(2)
	}
}
