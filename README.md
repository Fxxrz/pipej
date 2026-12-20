# pipej

Current release: **[0.1.0](https://github.com/Fxxrz/pipej/releases/tag/v0.1.0)** · [MIT License](LICENSE)

[Homebrew](#homebrew) · [Direct curl installer](#direct-installer-curl-without-homebrew) · [Asmond setup](#getting-started-with-asmond) · [Commands](#usage-and-commands) · [Data accuracy](#data-accuracy-and-availability) · [Troubleshooting](#troubleshooting) · [Documentation](#documentation)

pipej is a lightweight JSONL-to-MQTT telemetry bridge for Apple Silicon and Intel Macs. It reads a stream of JSON objects from [Asmond](https://github.com/Fxxrz/asmond), a local program or stdin and publishes selected measurements to an existing MQTT broker. It can automatically create a device and sensors in Home Assistant.

Asmond collects and displays macOS telemetry. pipej manages the source, validates its measurements, tracks freshness and forwards the current state to MQTT. Both projects can be used independently.

```text
Asmond / local program / JSONL stdin
                 |
               pipej
                 |
             MQTT broker
                 |
        Home Assistant / MQTT clients
```

## Preview

![pipej 0.1.0 terminal dashboard with an active generated chamber source](docs/images/pipej-menu.png)

*The interactive menu with a generated JSONL source and a private local test broker. The source and MQTT connection are active, and both selected metrics are available.*

<details>
<summary>Diagnostics view</summary>

![pipej 0.1.0 diagnostics showing input, MQTT acknowledgements and source status](docs/images/pipej-diagnostics.png)

*The diagnostics view reports bridge operation, data freshness and broker acknowledgement counts.*

</details>

## Features

- Managed local sources with start, stop and bounded restart attempts, or a traditional stdin pipeline.
- Prepared Asmond profile with the direct JSONL stream introduced in Asmond 1.4.0 and bounded record/follow compatibility for older versions.
- Generic JSON profile with explicit JSON Pointer mappings, metric types, units and optional availability fields.
- Keyboard-driven terminal menu, step-by-step setup, saved profiles, configuration checks and headless operation.
- MQTT 5 with verified TLS, credential files, QoS 1, automatic reconnect and a bounded latest-state model.
- Optional Home Assistant discovery with stable device and entity IDs, availability, appropriate units and display precision.
- Configurable source intervals, per-metric freshness and explicit handling of missing and stale readings.
- Native, reproducible macOS binaries with one linked third-party runtime module (Eclipse Paho MQTT 5).

## Requirements

- macOS 13 Ventura or newer, on Apple Silicon or Intel.
- An existing MQTT 5 broker, such as Mosquitto, with a TLS listener and dedicated login for live telemetry.
- [Asmond 1.4.0](https://github.com/Fxxrz/asmond/releases/tag/v1.4.0) or newer compatible Asmond stream interface for the recommended Mac telemetry source. Other JSONL sources have no Asmond dependency.

The compiled pipej executable requires neither a local Go installation nor Python. Python is only needed for a Python-based source, including Asmond. pipej runs with normal user permissions. Managed Power acquisition is currently excluded because it can require privileged sampling.

## Installation

### Homebrew

```sh
brew tap Fxxrz/pipej
brew install Fxxrz/pipej/pipej
pipej version
```

[Homebrew tap](https://github.com/Fxxrz/homebrew-pipej). If Homebrew requests explicit formula trust, review the formula and run `brew trust --formula Fxxrz/pipej/pipej`.

Update or uninstall through Homebrew:

```sh
brew update
brew upgrade Fxxrz/pipej/pipej
brew uninstall Fxxrz/pipej/pipej
```

### Direct installer (curl, without Homebrew)

Run the version-pinned download installer in a native terminal as your own user:

```sh
curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://raw.githubusercontent.com/Fxxrz/pipej/installer-v0.1.0/install-online.sh | /bin/bash
```

The download installer detects the native architecture and verifies both the existing 0.1.0 installer and matching release archive against their pinned SHA-256 sums before invoking the installer. The dedicated installer tag pins this helper independently of the already published Stable release. Download and inspect the helper before executing it if you prefer.

<details>
<summary>Manual download and explicit checksum verification</summary>

This version performs the same installation in a copyable shell block, with the expected checksums visible in the command.

```sh
(
  set -eu
  version=0.1.0
  case "$(uname -m)" in
    arm64) arch=arm64; sha=5ca3a774560a3e8686094c0a1a66accec582b53d38eb29e71a50c3c620ad12d6 ;;
    x86_64) arch=amd64; sha=acc8ab38c17462ebc4f01a956656aee889c2ee42e1a3aa02a3f6ffbce0f6cdd6 ;;
    *) echo "Unsupported Mac architecture" >&2; exit 1 ;;
  esac
  url="https://github.com/Fxxrz/pipej/releases/download/v$version"
  archive="pipej-$version-darwin-$arch.tar.gz"
  dir=$(/usr/bin/mktemp -d /private/tmp/pipej-download.XXXXXXXX)
  trap '/bin/rm -rf "$dir"' EXIT
  cd "$dir"
  /usr/bin/curl --disable --fail --silent --show-error --location \
    --proto '=https' --proto-redir '=https' \
    -o install.sh "$url/install.sh" -o "$archive" "$url/$archive"
  printf '%s  install.sh\n' 33c53fa3f7a9b6dbad9406dfd375a2d105155cb0a789410860da23a30f9e39cf |
    /usr/bin/shasum -a 256 -c
  /bin/bash ./install.sh install --archive "$archive" --sha256 "$sha" --version "$version"
)
```

</details>

The installer places the command at `~/.local/bin/pipej` and the versioned files under `~/.local/share/pipej/releases/`. It requires no sudo and supports upgrades, scoped uninstall, custom prefixes and rollback.

```sh
~/.local/bin/pipej version
~/.local/bin/pipej
```

Add `~/.local/bin` to your shell's PATH if you want to call `pipej` directly. See [Direct installation, manual downloads, updates and rollback](docs/install.md) for additional options. The [release page](https://github.com/Fxxrz/pipej/releases/tag/v0.1.0) also provides the archives, standalone installer and checksum list separately.

## Getting started with Asmond

Install [Asmond](https://github.com/Fxxrz/asmond#installation) separately if you want to forward its Mac telemetry.

```sh
pipej setup asmond
```

1. Choose the `asmond` telemetry profile and the managed Asmond source. Select available metrics and confirm the Asmond executable.
2. Select `direct` mode and set duration to `0` for continuous, file-free streaming. Choose an appropriate sampling interval.
3. Enter the MQTT host and TLS port, the CA file if your broker uses a private CA, and the paths to its dedicated username and password files.
4. Optionally enable Home Assistant discovery and set the device name.
5. Confirm the settings. pipej generates and retains a device ID, performs offline validation and offers an MQTT connection test.

```sh
pipej check asmond
pipej probe asmond
pipej start asmond --monitor
```

Stop with Ctrl+C. Omit `--monitor` for headless operation. You can also launch `pipej` to configure, start, stop or restart the saved profile from the terminal menu.

### Asmond source transports

| Transport | Behavior with duration 0 |
| --- | --- |
| `direct` | Continuous JSONL stream without creating a recording |
| `auto` | Checks capabilities, prefers direct streaming and can fall back to supported older CLIs. Defaults to a 3,600-second run. |
| `record_follow` | Bounded local recording and follow process. Defaults to 3,600 seconds, with a 64 MiB recording limit. |

A positive duration limits any mode. The managed-source settings default to CPU and memory at ten-second intervals. Select additional supported unprivileged groups as needed.


### Asmond metrics

| Group | Profile values |
| --- | --- |
| CPU | Host CPU utilization |
| Memory | Used RAM, used percentage and memory pressure |
| Temperatures | CPU, GPU and maximum reported temperatures |
| Battery | Charge, charging state, power and battery temperature |

CPU/GPU/SoC/Intel package power can also be mapped from an independently produced Asmond snapshot when those fields are supplied. Managed Asmond launches use unprivileged source groups, and optional readings depend on the actual source and hardware. See the [complete metric IDs and semantics](docs/configuration.md#asmond) and [Asmond's stream contract](https://github.com/Fxxrz/asmond/blob/v1.4.0/docs/recording.md).

Home Assistant can discover the selected metrics if discovery is enabled and its MQTT integration is connected to the same broker. By default, Asmond RAM is displayed in GiB with one decimal place in Home Assistant. The wire value remains bytes.

## Usage and commands

| Command | Purpose |
| --- | --- |
| `pipej` | Open the interactive menu |
| `pipej setup NAME` | Create or edit a saved profile |
| `pipej sources` | List stored profiles |
| `pipej import FILE NAME` | Import an existing JSON configuration |
| `pipej start NAME` | Run an explicitly managed source |
| `pipej start NAME --monitor` | Run with live diagnostic status |
| `pipej check NAME` | Offline configuration validation and exact MQTT ACL topics |
| `pipej probe NAME` | MQTT connection and authentication check |
| `pipej sample NAME < example.jsonl` | Inspect the mapping and availability of one observation |
| `source-command \| pipej -config FILE` | Read a JSONL pipeline directly from stdin |
| `pipej version` / `pipej --help` | Version and command help |

Check, probe and sample also accept JSON configuration file paths. Profiles are stored locally under `~/Library/Application Support/pipej/profiles/`. The configuration guide explains importing and editing profiles, the JSON schema and exit codes.

### Terminal controls

Use the arrow keys and Enter to operate the menu. Keys 1–7 select actions directly.

| Key | Action |
| --- | --- |
| 1 | Select a saved profile |
| 2 | Set up or edit the profile |
| 3 | Check the profile and optionally probe MQTT |
| 4 | Start the selected source |
| 5 | Stop the active run |
| 6 | Restart the active run |
| 7 | Open diagnostics |
| `?` | Contextual help |
| Esc | Return to the preceding view |
| `q` / Ctrl+C | Close the menu and stop its active run |

The setup assistant supports `:back` and `:cancel`. Enter keeps a displayed default. For literal command arguments, `:empty` represents an intentionally empty string. The selected profile is used for the next start. Stop and restart operate on the active run.

The terminal uses the Asmond-inspired Solar blue/cyan palette. To disable ANSI colors, run `NO_COLOR=1 pipej`. Use a native interactive ANSI terminal for the menu and live monitor.

## Generic JSON sources

A generic source can be an explicitly configured local executable, Python script, or stream of newline-delimited JSON objects. Map numeric or boolean fields through JSON Pointers, declare their units and select a source timestamp or receive-time freshness.

The repository includes a complete generated climate chamber example:

- [Example source](examples/chamber.py)
- [Generic mock configuration](examples/chamber.mock.json)
- [Asmond mock configuration](examples/asmond.mock.json)
- [Local mock Mosquitto configuration](examples/mosquitto-loopback.conf)

To try the example from a source checkout, start a separate local Mosquitto bound to loopback in one terminal:

```sh
mosquitto -c "$PWD/examples/mosquitto-loopback.conf"
```

In another terminal:

```sh
pipej check examples/chamber.mock.json
python3 examples/chamber.py | pipej -config examples/chamber.mock.json
```

An MQTT client can subscribe to `pipej/v1/mock/07ca2b00517f4ea779533e26/snapshot`. The generator periodically marks the humidity reading unavailable. This demo uses generated data and an isolated, explicit loopback-only plaintext mock broker.

To test Asmond's direct stream through the same local mock broker, run its synthetic source:

```sh
asmond stream --mock --groups cpu,memory --interval 2 \
  | pipej -config examples/asmond.mock.json
```

An existing Asmond mock recording can also be consumed through stdin:

```sh
asmond follow /path/to/selected-mock-session \
  | pipej -config examples/asmond.mock.json
```

## MQTT, security and reliability

- Live MQTT connections require verified TLS and dedicated credentials. pipej never falls back to plaintext. Plaintext is available only for explicit loopback mock fixtures.
- Use `pipej check PROFILE` to obtain the exact publish and subscribe topics for the broker ACL. The connection probe checks authentication; publish permissions and Home Assistant processing require separate verification.
- Selected metrics form a typed, non-retained snapshot. Stale or missing values become unavailable, and a disconnected broker does not create an unbounded queue of old measurements.
- Retained Home Assistant discovery metadata uses stable IDs. The [configuration guide](docs/configuration.md#mqtt-und-ha) describes availability, topic permissions and scoped entity cleanup.
- External sources are explicitly configured local programs executed directly under the bridge's user. pipej uses bounded restarts and cleans up its own process groups on controlled shutdown.
- The direct Asmond mode produces no recording file. The legacy record/follow compatibility mode has a duration and size limit.

## Data accuracy and availability

pipej takes the meanings and timestamps of measurements from the selected source. It forwards only the configured fields, keeps explicit unavailable values and retains real zero and false readings.

- For Asmond, CPU utilization is host-wide average usage. RAM usage is the source's documented memory accounting. The memory-pressure percentage is derived from the source's reported system-free percentage and is distinct from the native pressure state.
- Asmond power readings have the accuracy limits of the underlying estimated counters. Intel package and Apple Silicon SoC power retain separate identities. Actual available readings depend on the source, hardware and operating system. See [Asmond's data accuracy and hardware validation](https://github.com/Fxxrz/asmond#data-accuracy).
- Asmond observations retain original sample age and provenance where exposed. A reconnect or replay does not refresh an expired observation.
- Generic profiles explicitly choose original source timestamps or receive-time freshness. Receive-time mode establishes when pipej received a reading. The producer is responsible for its original measurement time.
- The bridge publishes current state at approximately one-second intervals. A very short source may complete before the next publish. A PUBACK confirms acceptance by the broker. Home Assistant's processing and sensor state are separate observations.

An active source can have unavailable metrics, and a connected MQTT session can publish an unavailable snapshot. Inspect the source, metric status and freshness separately when diagnosing a value.

## Troubleshooting

Start with the exact profile name and the offline configuration check.

```sh
pipej version
pipej sources
pipej check asmond
pipej probe asmond
pipej start asmond --monitor
```

| Symptom | Check |
| --- | --- |
| The configuration check fails | The first diagnostic identifies the field or input location. Check the selected profile, file permissions, metric IDs and broker address. |
| The MQTT probe fails | Check the broker's TLS listener, hostname, certificate chain or custom CA and dedicated credentials. |
| MQTT connects but metrics are unavailable | Check the actual source, selected fields, last input and freshness. A source may be running while a particular measurement is unavailable. |
| An Asmond run ends after an hour | Check the selected transport. Auto and record/follow use a finite default duration. Select direct and duration 0 for an ongoing stream. |
| Home Assistant does not discover the device | Verify its MQTT integration, discovery prefix and the exact publish/subscribe ACL topics from `pipej check`. |
| A profile is already running | Stop its owning pipej instance before starting another instance with the same device identity. |

The terminal's diagnostics page displays runtime counts, the last input, broker acknowledgements and retry status. Use `pipej sample PROFILE < generated.jsonl` for one mapping inspection without connecting to MQTT. A sample report contains metric IDs, mapping status and availability.

For support, provide the pipej version, native architecture, macOS version, source type and a relevant redacted diagnostic. Share generated fixtures and review excerpts before posting. Credential files and raw real recordings can contain sensitive information.

## Platform support and verification

The 0.1.0 release has native Apple Silicon and Intel validation. Both macOS archives are reproducibly built using Go 1.27.5.

| Environment | Validated paths |
| --- | --- |
| Apple Silicon native arm64 | Isolated TLS/MQTT, generated Asmond direct and legacy sources, generic JSONL, terminal, installer and Homebrew |
| Intel Mac mini, macOS 15.6, native x86_64 | Same generated-data paths, including native rebuild matching the released executable |
| GitHub-hosted macOS 15, arm64 and x86_64 | Release build, installer tests and public Direct Installer/Homebrew installation, version check, test and uninstall |

These checks cover the named environments. Actual sensor coverage follows [Asmond's hardware validation table](https://github.com/Fxxrz/asmond#hardware-validation-coverage).

[Release CI](https://github.com/Fxxrz/pipej/actions) · [Homebrew CI](https://github.com/Fxxrz/homebrew-pipej/actions) · [Test and verification guide](docs/verification.md)

Linux cross-builds exist as development checks. Native Linux runtime and deployment are separate qualifications. See the verification guide for coverage and remaining live operating scenarios.

## Resource usage

The current-state model retains the latest typed observation. The direct Asmond mode needs one source process and creates no recording file. The menu refreshes only when content changes. Headless mode avoids terminal rendering.

A short generated-data measurement of the exact 0.1.0 bridge on native Intel macOS 15.6 with a disposable TLS broker yielded:

| Phase | Duration | CPU share of one core | Bridge RSS |
| --- | ---: | ---: | ---: |
| Idle, MQTT connected | 15 s | 0.067% | 7,824–8,172 KiB |
| Generated input at approximately 1 Hz | 20 s | 0.050% | 8,172–8,572 KiB |

The measurements cover the bridge process and those two short phases, excluding Asmond and the broker. Separate operating tests are needed for long-duration operation, peak-sized input, real source overhead and physical sleep/wake or network transitions. The [verification guide](docs/verification.md) describes the repeatable generated footprint test.

## Data handling and privacy

pipej publishes the explicitly selected typed metrics and required state/status fields. Process names and lists, serial numbers, recording paths and arbitrary source strings are excluded from the Asmond metric contract. Mock and live identities have distinct MQTT namespaces.

The bridge stores saved profiles locally in its private profile directory. MQTT username and password are read from separate owner-only files. Keep those files and profiles out of distributed source examples and shared logs. Use a protected file path for custom CA trust, a trusted MQTT broker and the exact ACL topic list printed by the configuration check.

## Build from source

```sh
git clone https://github.com/Fxxrz/pipej.git
cd pipej
./scripts/build-macos.sh
```

The build requires the exact pinned Go version in `go.mod` (1.27.5 for 0.1.0). Run `dist/pipej-darwin-arm64 --help` on Apple Silicon or `dist/pipej-darwin-amd64 --help` on Intel. The terminal logo uses the Asmond-inspired Solar blue/cyan colors. `NO_COLOR=1` disables color.

## Documentation

- [Installation, updates, rollback and Homebrew](docs/install.md) (German)
- [Configuration, metrics, MQTT topics and Home Assistant](docs/configuration.md) (German)
- [Architecture](docs/architecture.md)
- [Tests and verification](docs/verification.md) (German)
- [Dependencies and license notices](docs/dependencies.md)
- [Asmond – macOS power, thermal and activity monitor](https://github.com/Fxxrz/asmond)

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup, test commands, reporting issues and source-contract changes.

## License

pipej is licensed under the [MIT License](LICENSE). Go and Paho license notices are included in each released package.
