// proxmox-helper is a terminal UI that runs on a Proxmox VE node.
package main

import (
	"flag"
	"fmt"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"proxmox-helper/internal/config"
	"proxmox-helper/internal/pve"
	"proxmox-helper/internal/ui"
	"proxmox-helper/internal/ui/guests"
	"proxmox-helper/internal/ui/host"
	"proxmox-helper/internal/ui/snapshots"
	"proxmox-helper/internal/ui/updates"
)

var version = "dev"

func main() {
	var (
		cfgPath     = flag.String("config", config.DefaultPath(), "path to the config file")
		writeConfig = flag.Bool("write-config", false, "write a default config file and exit")
		fake        = flag.Bool("fake", false, "use an in-memory fake node (for development)")
		showVersion = flag.Bool("version", false, "print the version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Println("proxmox-helper", version)
		return
	}
	if *writeConfig {
		if err := config.WriteTemplate(*cfgPath); err != nil {
			fatal(err)
		}
		fmt.Println("wrote", *cfgPath)
		return
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fatal(err)
	}

	var backend pve.Backend
	if *fake {
		backend = pve.NewFake()
	} else {
		if os.Geteuid() != 0 {
			fatal(fmt.Errorf("must run as root on the Proxmox node (or use --fake)"))
		}
		node, err := pve.NewNode()
		if err != nil {
			fatal(err)
		}
		backend = node
	}

	app := ui.New(backend.NodeName(), *fake,
		guests.New(backend, cfg),
		updates.New(backend, cfg.Updater),
		snapshots.New(backend),
		host.New(backend),
	)

	if _, err := tea.NewProgram(app, tea.WithAltScreen()).Run(); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "proxmox-helper:", err)
	os.Exit(1)
}
