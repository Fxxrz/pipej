# pipej

[MIT-Lizenz](LICENSE)

**pipej 0.1.0** ist eine Go/MQTT-Bridge für macOS 13 oder neuer. Eine Instanz liest UTF-8-JSONL von stdin oder einem lokal gestarteten Programm und veröffentlicht einen typisierten Snapshot. Das generische Profil bindet Quellen über ein JSON-Mapping an. Das Asmond-Profil verarbeitet Schema 1 von `asmond stream` und `asmond follow`. Home Assistant kann die freigegebenen Metriken per MQTT Discovery zu einem Gerät gruppieren.

## Verwaltete Quellen

`pipej` öffnet im Terminal das Verwaltungsmenü. Pfeiltasten und Enter bedienen die Auswahl, die Zahlen 1–7 rufen Aktionen direkt auf. `?` erklärt die markierte Aktion. Das Menü zeigt das ausgewählte Profil, den laufenden Prozess, die Datenfrische und die letzte MQTT-Bestätigung getrennt an. Bei der Ersteinrichtung führt es durch Quelle, Broker und Prüfung. `pipej setup asmond` öffnet denselben Assistenten direkt. Danach startet `pipej start asmond` die gewählte Quelle. Asmond 1.4.0 kann direkt und ohne Aufnahmedatei senden. Für kompatible ältere Stände gibt es den befristeten Aufnahmeweg. `pipej start asmond --monitor` zeigt den gewählten Transport und die Diagnose an.

Für einen Dauerlauf im Assistenten den Transport `direct` und das Laufzeitlimit `0` wählen. Automatische Konfigurationen behalten ihr bisheriges Limit.

`pipej sources` listet gespeicherte Profile. `pipej import FILE PROFILE` übernimmt eine bestehende Konfiguration. `pipej start FILE` und die stdin-Pipeline mit `pipej -config FILE` stehen weiterhin zur Verfügung. [Konfiguration](docs/configuration.md#profile-und-einrichtung)

## Installation

Für Apple Silicon und Intel gibt es versionsgebundene Archive mit SHA-256-Prüfsummen auf der [Release-Seite](https://github.com/Fxxrz/pipej/releases). Der Direktinstaller und der Homebrew-Tap verwenden dieselben Pakete. [Installation, Rollback und Homebrew](docs/install.md)

## Lokal ausprobieren

Mit Go 1.27.5 baut `./scripts/build-macos.sh` beide macOS-Architekturen nach `dist/`. `dist/pipej-darwin-arm64 --help` zeigt auf Apple Silicon die CLI-Hilfe mit dem Big-Money-ne-Logo in den Asmond-Solar-Farben. Mit `NO_COLOR=1` erscheint die Hilfe ohne ANSI-Farben.

Für die Demo in einem eigenen Terminal einen separaten Mosquitto-Prozess starten. Die Beispielkonfiguration bindet ihn an `127.0.0.1:39188`. Der Port muss frei sein.

```sh
mosquitto -c "$PWD/examples/mosquitto-loopback.conf"
```

Auf Apple Silicon die generierte Klimakammer in einem zweiten Terminal verbinden. Auf Intel den Build mit der Endung `-amd64` verwenden.

```sh
dist/pipej-darwin-arm64 check examples/chamber.mock.json
python3 examples/chamber.py | dist/pipej-darwin-arm64 -config examples/chamber.mock.json
```

Eine dritte Shell kann den Snapshot mit einem MQTT-Client lesen, etwa `mosquitto_sub -h 127.0.0.1 -p 39188 -t pipej/v1/mock/07ca2b00517f4ea779533e26/snapshot`. Die Luftfeuchte fällt im Demo-Intervall zeitweise aus, während die Temperatur weiter verfügbar bleibt. Die Demo erzeugt durchgehend neue Beobachtungen. Bei EOF endet `pipej` und signalisiert bei bestehender Verbindung die Nichtverfügbarkeit.

Eine ausgewählte Asmond-Mock-Aufnahme lässt sich mit dem installierten Asmond 1.4.0 weiterhin separat einlesen.

```sh
asmond follow /path/to/selected-mock-session \
  | dist/pipej-darwin-arm64 -config examples/asmond.mock.json
```

## Diagnose

- `pipej check config.json` prüft die Konfigurationsdatei offline und zeigt die MQTT-Topics an.
- `pipej sample config.json < probe.jsonl` prüft die erste JSONL-Zeile und zeigt pro Metrik den Mapping-Status und die Verfügbarkeit.
- `pipej probe config.json` testet MQTT-Verbindungsaufbau und Anmeldung. Der Aufruf meldet die benötigten Topics für die spätere ACL-Prüfung.
- `pipej -config config.json -monitor` zeigt im Terminal parallel zur laufenden Übertragung MQTT-Zustand, Quellenalter und die Anzahl verfügbarer Metriken. Die JSONL-Quelle wird wie sonst an stdin angeschlossen.

## Konfiguration und Betrieb

- [Profile, Datenvertrag und MQTT-Topics](docs/configuration.md)
- [Lokale Testläufe, Builds und spätere Live-Abnahme](docs/verification.md)
- [Architektur](docs/architecture.md) und [Abhängigkeiten](docs/dependencies.md)
