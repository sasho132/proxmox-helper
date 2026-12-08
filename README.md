# proxmox-helper

A terminal UI for looking after a Proxmox VE node, built with Go and
[Bubble Tea](https://github.com/charmbracelet/bubbletea). It runs **on the node
itself**, as root, and calls the standard Proxmox tools (`pvesh`, `pct`,
`qm`, `vzdump`, `qmrestore`, `pvesm`, `apt-get`). It has no API tokens and no
daemon, and it is a single static binary.

It replaces the earlier `lxc-updater` tool, whose functionality is now the
Updater tab.

## Tabs

Switch tabs with `1`–`4` or `tab`. Quit with `q`. If an update, restart,
snapshot, backup or upgrade is still running, the app asks before quitting.

### 1 · Guests

All containers and VMs on the node with live CPU, memory, disk, uptime, tags
and locks. The list refreshes every 5 s.

| Key | Action |
| --- | --- |
| `s` | start |
| `S` | shutdown (asks first) |
| `x` | stop (asks first) |
| `R` | reboot (asks first) |
| `c` | console: `pct enter`, or `qm terminal` (the VM needs a serial port) |
| `enter` | show the guest's config |
| `/` | filter by name, ID, tag or status |
| `o` | change sort order |
| `r` | refresh |

### 2 · Updater

Updates software inside LXC containers. For each running container it
detects:

- a **community-scripts helper** (`/usr/bin/update` from the Proxmox VE
  Helper-Scripts), which updates the app
- a **package manager**: apt-get, dnf5, dnf, yum, pacman, apk or zypper
- a plain **`update` script** on the PATH, such as your own `/usr/local/bin/update`
- a **custom command** from the config

Auto mode picks one in this order: custom > helper > `update` script >
package manager.

Update scripts, whether a helper or your own `update`, usually update only
their app, not the container's OS. So the `helper` and `update` methods
first upgrade the OS packages with the container's package manager, then run
the script. They show as e.g. `helper:jellyfin+apt-get` or `update+apt-get`.
If the OS upgrade fails, the script is not run. To run only the script, use
`helper-only` or `update-only`: press `m`, or set it in `updater.methods`.

Updates run in parallel (`concurrency`, 4 by default). After each update the
Updater checks `/var/run/reboot-required` and can restart the container for
you.

| Key | Action |
| --- | --- |
| `space` / `a` | select one / all running |
| `c` | count pending updates |
| `u` | update (asks first) |
| `R` | restart the selected containers, or all that need a restart |
| `m` | choose the update method for this session |
| `enter` | log for the container (`[` `]` move to the previous / next one) |
| `/` | filter |
| `r` | refresh and re-detect |
| `X` | abort running work |

With nothing selected, `c` and `u` act on the row under the cursor.

### 3 · Snapshots

Guests are listed on the left. The right side shows the selected guest's
snapshot tree, drawn like the Proxmox web UI, followed by its backups. `→`
and `←` move between the two sides.

| Key | Action |
| --- | --- |
| `n` | new snapshot (name, description, and RAM for running VMs) |
| `z` | roll back to the selected snapshot. Confirm with `y`, or `s` to roll back and start |
| `b` | back up now with `vzdump` (choose storage and mode: snapshot, suspend or stop) |
| `enter` on a backup | restore it (see below) |
| `d` | delete the selected snapshot or backup (protected backups are refused) |
| `L` | log of operations on the guest |

**Restore** can go to the backup's own VMID, which overwrites the guest if it
still exists; a running guest is stopped first. It can also go to a **new
VMID**, prefilled with the next free one. For a guest that still exists, the
default is a copy with new MAC addresses, never an overwrite. You can also
pick the target storage and whether to start the guest afterwards. Guests
that were deleted but still have backups appear in the list marked `✗`, so
you can restore them.

### 4 · Host

- CPU, memory, swap, root and `/boot` usage. `/boot` is shown only if it is
  a separate filesystem.
- Every storage with its usage. Nearly full and inactive storages are
  flagged.
- Proxmox services that are enabled but not running.
- Pending host updates, read from the local apt cache, so opening the tab
  never contacts the network.
- Whether a newer kernel is installed than the one running, meaning the host
  needs a reboot. The app never reboots the host itself.

| Key | Action |
| --- | --- |
| `c` | `apt-get update` |
| `p` | list upgradable packages |
| `u` | `apt-get dist-upgrade` in the background, keeping existing config files |
| `U` | `apt-get dist-upgrade` in the terminal, so you can answer prompts |
| `L` | log |

The confirm step warns you if `/boot` or `/` is nearly full.

## Install

You need Go 1.27+ to build (see `go.mod`). The binary is static, so the node needs only the
Proxmox tools it already has.

```bash
make build                      # bin/proxmox-helper for linux/amd64
make deploy HOST=root@pve       # build and copy it to /usr/local/bin on the node
```

Then, on the node:

```bash
proxmox-helper
```

`make build GOARCH=arm64` builds for ARM nodes.

### Try it without a node

```bash
make run        # same as: go run ./cmd/proxmox-helper --fake
```

`--fake` uses an in-memory node: guests, containers that can be updated,
snapshots, backups and host packages. A few failures are built in so the
error handling can be seen:

- the postgres update hits a dpkg lock
- CT 101 is on storage that can't take snapshots
- CT 106's backup to `pbs` fails

## Configuration

```bash
proxmox-helper --write-config   # writes a commented default config
```

The config lives at `$XDG_CONFIG_HOME/proxmox-helper/config.yaml`, which is
`/root/.config/...` when running as root. Use `--config PATH` to load a
different file. Every setting is optional. The main ones:

```yaml
refresh_interval: 5s          # Guests tab refresh
action_timeout: 3m            # start/shutdown/stop/reboot
show_templates: false
confirm_actions: true         # ask before shutdown/stop/reboot

updater:
  concurrency: 4              # containers checked/updated at once (1-16)
  check_timeout: 5m
  update_timeout: 30m
  reboot_timeout: 2m
  reboot_after_update: false  # restart containers that ask for it
  silent_helper: true         # run helper scripts without prompts (PHS_SILENT=1)
  snapshot_before_update: false
  snapshot_keep: 3            # keep this many preupd_* snapshots per container
  containers:
    only: []                  # globs on name or VMID
    exclude: ["db-*"]         # exclude wins over only
  methods:                    # per container, keyed by VMID or name
    105: apt-get
    jellyfin: helper-only     # app only; "helper" also upgrades OS packages
  overrides:                  # custom update command per container
    my-app: "cd /opt/app && git pull && systemctl restart app"
  distros:                    # replace a package manager's commands
    apt-get:
      update: "apt-get update && apt-get -y full-upgrade"
```

With `snapshot_before_update`, each container gets a snapshot named
`preupd_<date>_<time>` before it is updated. If the snapshot fails, that
container is not updated. Only `preupd_*` snapshots are ever pruned.

With `silent_helper: false`, helper scripts run in the terminal, one
container at a time.

## Command-line flags

| Flag | |
| --- | --- |
| `--fake` | use the in-memory fake node |
| `--config PATH` | config file to load |
| `--write-config` | write a commented default config and exit |
| `--version` | print the version |

## Notes and limits

- Run as root on a node. It manages the guests of **that node**; other
  cluster nodes' guests are not shown.
- Aborting (`X`) stops the command on the host. A process already running
  inside a container (such as `apt`) may keep going there.
- Interrupting a host `dist-upgrade` can leave packages half configured.
  Fix that with `dpkg --configure -a`.
- `--start` on rollback needs PVE 7.2 or newer. On ZFS, Proxmox refuses to
  roll back past newer snapshots, and the app shows its error message.

## Development

```bash
make test   # go test ./...
make vet
```

```
cmd/proxmox-helper/     entry point, flags
internal/pve/           Backend interface; node.go etc. call the Proxmox tools, fake*.go is the --fake node
internal/updater/       container update detection, methods, scripts, pre-update snapshots
internal/config/        YAML config and the --write-config template
internal/ui/            tab shell (app.go), shared theme and formatting
internal/ui/guests/     Guests tab
internal/ui/updates/    Updater tab
internal/ui/snapshots/  Snapshots tab (snapshots, backups, restore)
internal/ui/host/       Host tab
```

Each tab implements `ui.Screen`. To add a feature, extend `pve.Backend`,
implement it in both the real node and the fake one, and the UI can be
developed and tested with `--fake`.

## License

MIT, see [LICENSE](LICENSE).
