# Contributing to pipej

Bug reports and small, focused improvements are welcome. Use [GitHub Issues](https://github.com/Fxxrz/pipej/issues) for bugs and feature proposals.

## Reporting problems

Include the pipej version, macOS version, native architecture, source type and a description of the expected and observed behavior. When relevant, include:

- The redacted result of `pipej check PROFILE` and `pipej probe PROFILE`.
- The source, data and MQTT states shown in the diagnostic view.
- A minimal generated JSONL fixture and matching configuration that reproduces the problem.
- The Asmond version and selected source transport for Asmond-related problems.

Review diagnostics before sharing. Omit credentials, private broker addresses, personal paths, real recordings and device identifiers that are unrelated to the reproduction.

## Development setup

Install the exact Go toolchain declared in `go.mod`. The current Stable release uses Go 1.27.5.

```sh
git clone https://github.com/Fxxrz/pipej.git
cd pipej
go mod verify
go vet ./...
go test -race -count=1 ./...
python3 -B tests/source_export_test.py
```

The optional integration harness uses its own generated credentials, certificates, loopback MQTT broker and mock sources. Refer to the [verification guide](docs/verification.md) for the required test tool paths, active-case checks, package verification and native terminal tests. Run integration tests in a disposable environment. Use the existing tests for source lifetime, freshness, MQTT reconnect and shutdown when modifying these paths.

## Project boundaries

Keep JSONL framing, profile mapping, runtime freshness, MQTT and Home Assistant discovery as separate responsibilities. New data sources should use the existing profile and source contracts. Asmond's acquisition and sensor interpretation belong to [Asmond](https://github.com/Fxxrz/asmond), whose direct stream is a separate producer interface.

Discuss runtime dependency, transport security and source-contract changes before proposing a larger implementation. Document behavioral changes and update the applicable regression tests. Use generated fixtures for examples and tests.

See [Architecture](docs/architecture.md), [Dependencies and licensing](docs/dependencies.md) and the [configuration contract](docs/configuration.md).

Contributions are subject to the project's [MIT License](LICENSE).
