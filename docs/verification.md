# Pipej lokal prüfen

Für reproduzierbare Builds gilt die exakte Go-Version aus `go.mod`. Die Tests verwenden generierte Messwerte. Für die MQTT-Integration startet der Test einen eigenen Mosquitto auf einem zufällig gewählten Loopback-Port. Der Broker verwendet eine generierte CA, verifiziertes TLS, getrennte Bridge- und Beobachterkonten und flüchtigen Speicher.

## Build und lokale Tests

```sh
go mod verify
go vet ./...
go test -race -count=1 ./...
python3 -B tests/source_export_test.py
./scripts/build-macos.sh dist/verification
```

Die optionale Integration braucht absolute Pfade. `PIPEJ_TEST_BINARY` muss zur Architektur des Test-Macs passen. Der Test mit `PIPEJ_TEST_PYTHON` benutzt ein Pseudoterminal und prüft das Menü sowie den Monitor bei blockierter Ausgabe. Die Asmond-Fälle verwenden nur generierte Daten aus explizit ausgewählten Test-Checkouts. Setze `PIPEJ_TEST_ASMOND_LEGACY` für einen separaten Stand mit der früheren Aufnahme-Schnittstelle. Ohne die jeweiligen Eingaben meldet `go test -v` die Fälle als übersprungen.

```sh
export PIPEJ_TEST_MOSQUITTO=/absolute/path/to/mosquitto
export PIPEJ_TEST_PASSWD=/absolute/path/to/mosquitto_passwd
export PIPEJ_TEST_BINARY=/absolute/path/to/native/pipej
export PIPEJ_TEST_PYTHON=/absolute/path/to/python3
export PIPEJ_TEST_ASMOND=/absolute/path/to/asmond-test-checkout
export PIPEJ_TEST_ASMOND_LEGACY=/absolute/path/to/asmond-legacy-test-checkout
go test -race -v -count=1 ./...
PIPEJ_TEST_MEASURE=1 go test -count=1 -v -run '^TestFootprint$' ./tests
```

Die MQTT-Tests prüfen die Ablehnung falscher Zugangsdaten, fremder Trust-Roots und nicht erlaubter Publikationen sowie die Wiederverbindung nach einem flüchtigen Broker-Neustart. Discovery wird auf MQTT-Ebene geprüft. Die Home-Assistant-Geräteregistrierung, Statistik und Migration brauchen einen separaten Test in einer Home-Assistant-Testinstanz. Die Ressourcenstichprobe misst den Bridge-Prozess in kurzen Phasen im Leerlauf, mit Eingaben und bei Brokerausfall. Ein mehrstündiger Lauf, Systemschlaf und Netzwechsel brauchen eine eigene Abnahme.

## GitHub Actions

Der Workflow `tests` prüft auf GitHub-gehosteten macOS-Runnern beide nativen Architekturen. Er verifiziert die festgelegte Go-Toolchain, führt Unit- und Race-Tests aus, baut die Release-Archive und prüft die Direktinstallation der jeweiligen Architektur. Die isolierten TLS-, Asmond- und PTY-Integrationstests mit ihren optionalen Testwerkzeugen werden zusätzlich lokal ausgeführt.

## Pakete und Quellbaum prüfen

```sh
./scripts/build-release.sh dist/verify-release-a
./scripts/build-release.sh dist/verify-release-b
(cd dist/verify-release-a && shasum -a 256 -c SHA256SUMS)
diff -rq dist/verify-release-a dist/verify-release-b
python3 -B tests/install_test.py dist/verify-release-a /absolute/path/to/older-packages
```

Die Installertests benötigen ein früheres Archiv derselben Architektur und verwenden eigene temporäre Präfixe. Verwende ein Archiv bis 0.1.0-dev.12, um den Wechsel vom früheren Paketlayout zu den Paketen mit eigener MIT-Lizenz abzudecken. Der Test prüft Installation, Upgrade, Rollback, erneute Aktivierung und Deinstallation. Überprüfe die vier Lizenz- und Hinweisdateien zu Go und Paho sowie `LICENSE` in beiden Binärarchiven. Prüfe beide Architekturblöcke der erzeugten Homebrew-Formel und vergleiche die angegebenen Hashes mit den Paketdateien.

Kontrolliere sowohl die Dateiliste und die Inhalte des geprüften Git-Trees als auch das separate `git archive`. Das Archiv berücksichtigt `export-ignore`. Ein veröffentlichter Git-Tree enthält alle dort versionierten Dateien. Der Sicherheitscheck verwendet die Go-Datenbank für Quellcode und beide tatsächlich gepackten Binärdateien. Halte den Stand der Datenbank beim Ergebnis fest.

Die Entwicklungsvorschau 0.1.0-dev.14 wurde auf Apple Silicon und Intel mit generierten Daten sowie mit nativen Installer- und lokalen Tap-Tests geprüft. Eine erneute native Abnahme auf beiden Architekturen gilt jeweils dem konkret vorgesehenen Freigabestand. Ein Cross-Build belegt die Kompilierbarkeit für das jeweilige Ziel.
