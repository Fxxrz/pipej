# Installation von pipej auf macOS

Die Pakete brauchen macOS 13 (Ventura) oder neuer. Der Direktinstaller prüft die Systemversion vor Installation und Rollback. Die Homebrew-Formel verwendet dieselbe Mindestversion.

## Direktinstallation

Für die direkte Installation ohne Homebrew gibt es den versionsgebundenen Download-Installer. Verwende ein natives Terminal und führe ihn als normaler Benutzer aus.

```sh
curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://raw.githubusercontent.com/Fxxrz/pipej/installer-v0.1.0/install-online.sh | /bin/bash
```

Der Helper wählt die passende Architektur und prüft das veröffentlichte Installationsskript sowie das Archiv anhand fest hinterlegter SHA-256-Summen. Danach führt er dieselbe geprüfte Installationsroutine von 0.1.0 aus. Der eigene Installer-Tag bindet den Helper an diese Version. Für einen abweichenden absoluten Installationspfad kannst du `--prefix` übergeben:

```sh
curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
  https://raw.githubusercontent.com/Fxxrz/pipej/installer-v0.1.0/install-online.sh | /bin/bash -s -- --prefix "$HOME/tools/pipej"
```

Die [README](../README.md#direct-installer-curl-without-homebrew) enthält alternativ den vollständig ausgeschriebenen Download- und Prüfsummenblock.

Für einen manuellen Download lade die zur Version gehörenden Dateien von der [Release-Seite](https://github.com/Fxxrz/pipej/releases/tag/v0.1.0) herunter. Wähle das Versionsarchiv für deinen Mac. Apple Silicon verwendet `darwin-arm64`, Intel `darwin-amd64`. Beziehe die SHA-256-Prüfsumme für das gewählte Archiv aus der vertrauenswürdigen Release-Angabe. Lade das zugehörige `install.sh` getrennt herunter und prüfe es vor dem Ausführen.

```sh
/bin/bash ./install.sh install \
  --archive ./pipej-0.1.0-darwin-arm64.tar.gz \
  --sha256 DEIN_ARCHIV_SHA256 --version 0.1.0
~/.local/bin/pipej version
```

Der direkte Installer verwendet macOS-Systemwerkzeuge. Gib `--prefix /absoluter/pfad` an, wenn du ein anderes eigenes Zielverzeichnis möchtest. Standardmäßig liegt der Befehl unter `~/.local/bin/pipej`. Die geprüften Pakete liegen unter `~/.local/share/pipej/releases/`. Der Installer prüft Programmarchitektur, Version, Prüfsumme, Dateitypen und Größen. Er lehnt unsichere Ordner, fremde Befehle und Schreibrechte aus macOS-ACLs ab.

Der Installer läuft mit Benutzerrechten. Er schreibt ausschließlich in den ausgewählten Präfix und in ein eigenes temporäres Prüfverzeichnis. Vor dem Entpacken prüft er den Systempfad und das Prüfverzeichnis auf unsichere ACL-Zugriffsrechte. Nutze zunächst den vollständigen Befehlspfad, wenn `~/.local/bin` noch außerhalb deines `PATH` liegt. Eine bestehende Homebrew-Installation wird über Homebrew verwaltet.

### Aktualisieren, zurückwechseln und deinstallieren

Falls das Installationsskript aus dem automatischen Download nicht mehr vorliegt, lade die zu Stable 0.1.0 gehörende Fassung in ein eigenes Download-Verzeichnis und prüfe sie:

```sh
/usr/bin/curl --disable --fail --silent --show-error --location \
  --proto '=https' --proto-redir '=https' \
  -o pipej-install-0.1.0.sh https://github.com/Fxxrz/pipej/releases/download/v0.1.0/install.sh
printf '%s  pipej-install-0.1.0.sh\n' 33c53fa3f7a9b6dbad9406dfd375a2d105155cb0a789410860da23a30f9e39cf |
  /usr/bin/shasum -a 256 -c
```

Wiederhole zur Aktualisierung die Direktinstallation mit dem Archiv, der Prüfsumme und der Version des neuen Releases. Der Wechsel des aktiven Befehls erfolgt erst nach der Prüfung und atomar. Eine bereits installierte Version kann erneut aktiviert werden, wenn ihr Paket bytegleich ist. Für einen Rückwechsel muss die alte Version noch im selben Präfix liegen. Der Installer prüft auch deren gespeicherte Dateien und die ausführbare Version.

```sh
/bin/bash ./pipej-install-0.1.0.sh rollback --version VORHERIGE_VERSION
/bin/bash ./pipej-install-0.1.0.sh uninstall
```

Gib bei beiden Befehlen denselben `--prefix` an, wenn du einen eigenen Pfad verwendet hast. Die Deinstallation entfernt den verwalteten Befehl und die geprüften Versionspakete. Profile und Zugangsdaten unter `~/Library/Application Support/pipej` bleiben für eine spätere Neuinstallation erhalten. Beende einen laufenden pipej-Prozess vor dem Entfernen. Bei einem harten Abbruch können ein privates temporäres Verzeichnis oder eine Installationssperre übrig bleiben. Prüfe vor dem Aufräumen, ob noch ein Installer läuft.

## Homebrew

Der projektbezogene Tap liegt unter [Fxxrz/homebrew-pipej](https://github.com/Fxxrz/homebrew-pipej). Installiere die veröffentlichte Stable-Version mit Homebrew.

```sh
brew tap Fxxrz/pipej
brew install Fxxrz/pipej/pipej
pipej version
```

Falls Homebrew für die Formel eine ausdrückliche Vertrauensentscheidung anfordert, prüfe die Formel im Tap. Mit `brew trust --formula Fxxrz/pipej/pipej` kannst du diese Formel freigeben. Updates und Deinstallation erfolgen anschließend über Homebrew.

```sh
brew update
brew upgrade Fxxrz/pipej/pipej
brew uninstall Fxxrz/pipej/pipej
```

Intel-Nutzer können auch den Direktinstaller verwenden. Homebrew beschreibt die geplante Beendigung seines Intel-Supports in den [Supportstufen](https://docs.brew.sh/Support-Tiers).

## Pakete und Homebrew-Tap vorbereiten

`scripts/build-release.sh` benutzt den im Projekt festgelegten Go-Toolchain und schreibt zwei deterministische Archive, das Installer-Skript und die passende `SHA256SUMS` in ein neues Ausgabeverzeichnis.

```sh
./scripts/build-release.sh dist/release
(cd dist/release && shasum -a 256 -c SHA256SUMS)
```

Der Tap nutzt dieselben versionsgebundenen Archive mit einer eigenen fest eingebauten Prüfsumme je Architektur. Homebrew übernimmt Installation, Aktualisierung und Deinstallation. Erzeuge die Formel lokal, sobald die Release-Adresse und Projektseite feststehen. `TAP_TREE` bezeichnet den lokalen Tap-Checkout, `VERSION` die exakte gebaute Version, und die beiden URL-Variablen bezeichnen HTTPS-Adressen.

```sh
mkdir -p "$TAP_TREE/Formula"
./scripts/render-homebrew.sh "$VERSION" dist/release \
  "$PROJECT_HOMEPAGE" "$RELEASE_ASSET_DIRECTORY" > "$TAP_TREE/Formula/pipej.rb"
```

Vor der Freigabe muss die geplante Veröffentlichungsadresse bestätigt sein. Die Pakete und die Formel enthalten ab 0.1.0-dev.13 die MIT-Lizenz von pipej und die Lizenztexte der Laufzeitkomponenten. Die Formel setzt das lizenzierte Paketlayout ab 0.1.0-dev.13 voraus. Für frühere Vorschauen prüft der Direktinstaller deren bisherige Dateiliste weiterhin bei Installation, Upgrade, Rollback und Deinstallation. Vergleiche die öffentlich abgerufenen Release-Archive mit den in der Formel eingetragenen Prüfsummen, prüfe die Installation auf beiden Mac-Architekturen und veröffentliche danach die Formel im Tap. [Homebrew-Dokumentation für eigene Taps](https://docs.brew.sh/How-to-Create-and-Maintain-a-Tap)

## Quellarchiv vorbereiten

Erzeuge einen Quell-Snapshot aus dem geprüften Commit mit `git archive --format=tar HEAD`. Prüfe vor dem Weitergeben seine Dateiliste. `.gitignore` hält lokale Anweisungen, Konfigurationen, Aufnahmen und Testausgaben aus dem regulären Git-Stand. `.gitattributes` filtert diese Pfade zusätzlich aus Quellarchiven. Lege private Profile unter `private/` oder als `*.local.json` ab. Verwende für eine spätere Veröffentlichung einen geprüften Snapshot, da frühere Commits weiterhin ältere Dateistände enthalten können.

Starte `scripts/build-release.sh` im pipej-Git-Checkout. Das Skript exportiert den geprüften HEAD-Commit in ein privates Build-Verzeichnis und erzwingt die exakte Go-Version aus `go.mod`. Nur Dateien dieses Commits gehen in den Paket-Build ein. Für einen abweichenden Stand verwende den passenden lokalen Checkout. Die macOS-Binärpakete enthalten eine feste Liste aus Programm, Version und Lizenzhinweisen. Die Git-Ausschlüsse lassen sich lokal mit `python3 -B tests/source_export_test.py` prüfen.
