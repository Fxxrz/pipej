# Konfiguration und Datenvertrag

Die Konfiguration ist ein JSON-Objekt mit `schema: 1`, `profile`, `mock`, `device_id`, `metric_allowlist` und `mqtt`.

## Profile und Einrichtung

`pipej` öffnet im interaktiven Terminal das Verwaltungsmenü. Pfeiltasten und Enter wählen Aktionen aus, die Zahlen 1–7 sind direkte Kürzel. `?` öffnet die Hilfe zur markierten Aktion. `Esc` kehrt aus der Profilwahl, Hilfe oder Diagnose zum Hauptmenü zurück. `q`, Strg+C und Strg+Z beenden das Menü und den von ihm gestarteten Lauf kontrolliert. Beim Schließen des Terminals räumt pipej seine verwaltete Quelle über SIGHUP auf.

Ist noch kein gültiges Profil vorhanden, führt Enter zur Einrichtung. Mit `pipej setup asmond` lässt sie sich direkt öffnen. Der Assistent fragt in drei Schritten nach:

1. Quelle und Metriken, einschließlich Eingabeart und Programm, Asmond-Metriken oder generischen JSON-Pointern.
2. MQTT und Home Assistant, einschließlich Dateireferenzen für TLS und Zugangsdaten sowie optionaler Discovery.
3. Zusammenfassung und Speicherung, einschließlich Offline-Validierung und optionalem MQTT-Anmeldetest.

`:back` geht zum vorigen Schritt. Fertige Schritte liefern beim erneuten Besuch die Vorgaben. `:cancel` verwirft den Entwurf. Die Geräte-ID wird bei einem neuen Profil erzeugt und bleibt beim Bearbeiten erhalten. Erst die ausdrückliche Speicherbestätigung schreibt die Datei. Die MQTT-Probe startet nur nach ausdrücklicher Zustimmung. Vor einer Asmond-Kompatibilitätsprüfung zeigt der Assistent das tatsächlich ausgewählte Programm und die Optionen. Der Dialog blendet gespeicherte generische Argumente aus und übernimmt eingegebene Argumente einschließlich Leerzeichen. Enter übernimmt die Vorgabe. `:empty` setzt ein leeres Argument. Gib einen führenden Doppelpunkt doppelt ein, wenn er zum Argument gehört. Die Topic-Rechte werden separat abgenommen.

Profile liegen unter `~/Library/Application Support/pipej/profiles` auf macOS. Speichern prüft das fertige JSON gegen das 64-KiB-Limit des Lesers und verwendet danach eine private temporäre Datei und atomaren Austausch. Ein konkurrierender Edit derselben Konfiguration wird erkannt. `pipej sources` listet die Namen. `pipej import FILE PROFILE` liest eine bestehende Datei, erhält die Geräte-ID und löst früher relative TLS- und Credential-Dateireferenzen anhand des aktuellen Arbeitsverzeichnisses auf. Import überschreibt kein vorhandenes Profil. Bestehende `-config FILE`-Pipelines können ihre Datei direkt verwenden.

Das ausgewählte Profil gilt für die Prüfung und den nächsten Start. Stopp und Neustart betreffen den aktiven Lauf, auch wenn bereits ein anderes Profil ausgewählt ist. Die Hauptansicht zeigt Quellenprozess, Datenfrische, MQTT-Verbindung und den letzten bestätigten Snapshot (PUBACK). Ein aktiver Prozess und eine MQTT-Bestätigung können gemeinsam mit abgelaufenen Messwerten erscheinen. Die Diagnose zeigt Zähler, letzten Datensatz, Fehler und die letzten sechs Menüereignisse. `pipej start PROFILE --monitor` bietet die Diagnose im Vordergrund. Aufrufe ohne Argumente und ohne interaktives Terminal geben die CLI-Hilfe mit Exitcode 2 aus. `setup` braucht ein Terminal. `start`, `sources`, `import`, `check` und `probe` lassen sich ohne Menü ausführen. `check`, `sample` und `probe` akzeptieren einen Datei- oder Profilnamen. Mit genau einem Profil kann der Name entfallen. `start`, `check`, `sample` und `probe` behandeln einen einfachen Namen als Profil. Dateien ohne `.json`-Endung werden mit explizitem Pfad angegeben, etwa `./fixture`.

Bei vorhandener HA-Discovery verhindert der Profileditor Entfernungen und Änderungen der Bedeutung bestehender Metriken sowie das Umschalten des Brokers oder Präfixes. Neue Metriken sind möglich. Eine spätere Änderung, die vorhandene Entitäten ablöst, braucht die Abnahme der gezielten Discovery-Bereinigung. Die direkte Option `-config FILE` eignet sich für bestehende manuell verwaltete Dateien.

## Konfiguration prüfen

```sh
pipej check config.json
```

Der Check verwendet dieselbe Validierung wie beim Start. Er prüft striktes JSON, Feldtypen, Profil, Metrik-Allowlist, JSON Pointer im generischen Profil, MQTT-Einstellungen und referenzierte CA- und Zugangsdaten-Dateien. Die Ausgabe enthält bei Erfolg Profil, Anzahl der Metriken, MQTT-Modus und die genauen ACL-Topics. Bei JSON-Syntax- und Typfehlern zeigt sie Zeile und Spalte, bei fachlichen Fehlern das betroffene Feld, sofern zuordenbar. Array-Indizes in Fehlermeldungen beginnen bei null. Der Check meldet den ersten Fehler und verwendet Exitcode 2. Ein erfolgreicher Check hat Exitcode 0.

Für Skripte liefert `pipej -config config.json -check-config` weiterhin ausschließlich `publish`- und gegebenenfalls `subscribe`-Zeilen auf stdout. Beide Aufrufe arbeiten offline. Die Prüfung der Broker-Anmeldung, ACLs und konkreten JSONL-Eingabedaten erfordert einen getrennten Test.

Beim laufenden Betrieb stehen Exitcode 0 für reguläres Quellenende oder Signal, 1 für Eingabefehler oder ausgeschöpfte Wiederholungen und 2 für CLI- oder Konfigurationsfehler. EOF auf stdin oder am regulär beendeten generischen Programm bleibt ein reguläres Ende, auch ohne Messwerte. Exitcode 0 bestätigt das lokale Quellenende. Ein letztes Sample kurz vor EOF kann vor dem nächsten MQTT-Snapshot enden. Für den Nachweis der Brokerannahme beobachte den PUBACK einer laufenden Quelle. Verbindungsfehler werden mit Backoff erneut versucht, solange pipej läuft. Diagnoseausgaben können bei einem blockierten Terminal oder stderr-Kanal entfallen, damit die Bridge weiterarbeiten und bereinigen kann.

`device_id` ist ein lokaler, dauerhafter, opaker Wert aus 24 Kleinbuchstaben-Hexziffern (zum Beispiel aus `openssl rand -hex 12`). Dieselbe ID pro Quelle nur in einer laufenden Instanz verwenden. Mock und Echtbetrieb verwenden getrennte MQTT- und HA-Namensräume. Die Allowlist enthält 1–32 explizite Metrik-IDs. IDs sind 1–40 Zeichen lang, bestehen aus ASCII-Kleinbuchstaben, Ziffern, Bindestrichen oder Unterstrichen und beginnen alphanumerisch.

## JSONL-Probe und MQTT-Verbindung

```sh
pipej sample config.json < probe.jsonl
pipej probe config.json
```

`sample` verarbeitet die erste vollständige JSONL-Zeile von stdin mit dem gewählten Profil und der konfigurierten Allowlist. Der Mapping-Status unterscheidet beispielsweise einen fehlenden Pfad (`missing_path`) von einem falsch typisierten Wert (`invalid_type_or_range`). Die Spalte `AVAILABILITY` berücksichtigt zusätzlich Frische und Quellenstatus. Bei älteren Proben können Metriken deshalb korrekt zugeordnet und trotzdem abgelaufen sein. Die Ausgabe enthält Metrik-IDs und Status, keine Messwerte. Exitcode 0 steht für vollständig verfügbare Metriken, 1 für Eingabefehler oder mindestens eine unverfügbare Metrik und 2 für Aufruf- oder Konfigurationsfehler.

`probe` verwendet die konfigurierte Verbindung und dieselbe TLS-Prüfung wie der laufende Betrieb. Er meldet das Ergebnis einer Anmeldung mit einer zufälligen, separaten Client-ID. MQTT-seitig sendet er nur `CONNECT` und `DISCONNECT`. Ein erfolgreicher Probe-Aufruf hat Exitcode 0. Das Ergebnis gilt für den Verbindungsaufbau mit der Probe-ID. Die ausgegebenen Topic-Rechte und die Discovery gehen in die separate Abnahme am freigegebenen Broker ein.

## Live-Status im Terminal

```sh
python3 examples/chamber.py | pipej -config examples/chamber.mock.json -monitor
```

Die optionale Ansicht läuft während der normalen Übertragung. Sie zeigt Quellenzustand und Quellenalter, Verbindungsversuche und Abbrüche, Eingaben und verworfene Beobachtungen, bestätigte MQTT-Snapshots, aktive Metrikanzahl, Neustarts und Laufzeit. Letzte Eingabe, letzter PUBACK und letzte Fehler sind sichtbar. Die Ansicht zeigt keine Messwerte. Sie zeichnet einmal pro Sekunde neu und passt die sichtbaren Zeilen an die Terminalgröße an. `-monitor` braucht ein ANSI-fähiges Terminal auf stderr, während die Quelle stdin belegt. Strg+C und Strg+Z stoppen den Prozess regulär. `NO_COLOR=1` schaltet die Akzentfarben ab.

## Lokale Quellen starten

`pipej start FILE [--monitor]` verwendet zusätzlich zur normalen Konfiguration das optionale Objekt `launch`. Die bisherigen `-config FILE`-Aufrufe lesen wie gewohnt von stdin. `check` sowie `probe` starten keine Quelle.

```json
{"kind":"command","executable":"/absolute/path/to/python3","args":["/absolute/path/to/sensor.py"],"idle_seconds":30}
```

Das Programm wird direkt mit einer Argumentliste gestartet. Der Programmpfad, seine Verzeichnisse und konfigurierte Asmond-Skripte müssen root oder dem ausführenden Konto gehören. Schreibrechte für vertrauenswürdige Systemgruppen sind zulässig (auf macOS auch `admin`). Zusätzliche ACL-Schreibrechte und andere fremd beschreibbare Pfade werden abgelehnt. Generische Programmargumente bleiben Teil der eigenen Quellkonfiguration. Referenzierte Skripte und Zugangsdaten gehören in entsprechend geschützte Dateien. Stdout enthält vollständige JSONL-Zeilen, stdin bleibt geschlossen. Programme gelten als vertrauenswürdig lokaler Code. Das Programm muss innerhalb von 15 Sekunden eine gültige JSONL-Zeile liefern oder regulär enden. Ein optionaler `idle_seconds`-Wert überwacht anschließend Stille. Bei 0 bleibt der Zeitwächter nach der ersten gültigen Zeile deaktiviert. Wenn ein eigenes Programm das Asmond-Profil verwendet, gelten `ended` und `stopped` bei Exitcode 0 als regulärer Abschluss. Fehlerstatus oder fehlgeschlagene Kindprozesse führen zu einem Fehler. Fehlerhafte JSONL-Zeilen stoppen die Quelle. Bei Absturz oder Timeout gibt es höchstens drei Wiederholungen mit 1, 2 und 4 Sekunden Pause. Nach einem ausreichend lange stabilen Lauf steht das Budget erneut zur Verfügung.

```json
{"kind":"asmond","executable":"/absolute/path/to/python3","script":"/absolute/path/to/asmond.py","mode":"direct","groups":["cpu","memory"],"interval_seconds":10,"duration_seconds":0}
```

`script` entfällt bei einem installierten Asmond-CLI. Ohne `groups` und `interval_seconds` erfasst pipej CPU und RAM alle 10 Sekunden. Zulässige Gruppen sind `cpu`, `memory`, `temperatures` und `battery`. Automatisch gestartetes Asmond nutzt nur diese unprivilegierten Gruppen.

| `launch.mode` | Startverhalten | `duration_seconds` fehlt oder ist 0 |
| --- | --- | --- |
| `auto` oder nicht gesetzt | Prüft `stream --capabilities`. Bei einem erkennbar älteren CLI mit `record` und `follow` steht der Aufnahmeweg bereit. | 3600 Sekunden |
| `direct` | Erfordert den geprüften Direktstream und schreibt keine Aufnahme. | Läuft bis zum Stoppsignal |
| `record_follow` | Startet einen Recorder und einen Follower im eigenen privaten Staging-Verzeichnis. Die Aufnahme endet nach dem Laufzeit- oder 64-MiB-Limit. | 3600 Sekunden |

Ein positives `duration_seconds` bleibt in allen Modi wirksam. Asmond 1.4.0 bietet den Direktstream als stabile Version. Alte Versionen ohne beide Aufnahmebefehle melden einen Kompatibilitätsfehler. Eine fehlerhafte Capability-Antwort bricht den Start ab. Die Prüfung startet die konfigurierte Datei mit einem kurzen, begrenzten Abfrageaufruf. `pipej check` bleibt offline.

Im Direktmodus bedeutet `idle_seconds: 0` einen automatischen Zeitwächter von mindestens 15 Sekunden oder drei Messintervallen. Ausbleibendes oder abgeschnittenes Ende und unerwartete Prozessfehler können einen begrenzten Neustart auslösen. Asmond-Exitcode 2 beendet den Versuch sofort als Konfigurationsfehler. Das separate Messwertlimit prüft die ursprüngliche Quellenzeit. Nach einem Rücksprung der UTC-Uhr kann ein laufender Asmond-Prozess neue Messwerte in Sequenzreihenfolge liefern. Bereits verwendete Zeitstempel verlängern die Gültigkeit nicht. Nach einem Quellenneustart wartet pipej auf einen Zeitstempel oberhalb des höchsten bisher akzeptierten UTC-Werts. Beim Stoppen hat der Direktstream bis zu 12 Sekunden für die eigene Bereinigung.

Aufnahmen des Fallbacks liegen im privaten Runtime-Verzeichnis und sind nach Geräte-ID sowie Live-/Mock-Namensraum getrennt. Bei regulärem Ende entfernt pipej sein eigenes Staging-Verzeichnis. Vorhandene Verzeichnisse nach einem harten Abbruch bleiben zur Prüfung erhalten. Die Oberfläche übernimmt keine stderr-Ausgaben der Kinder.

Ein Lock pro Benutzer, Gerät und Live-/Mock-Namensraum schützt lokale Starts vor konkurrierenden MQTT-Client-IDs. Andere Rechner benötigen eine eigene Geräte-ID. Beenden signalisiert die eigens gestarteten Prozessgruppen und räumt deren Pipes auf. Programme, die sich selbst aus der Gruppe lösen, liegen außerhalb dieses Mechanismus.

## Generisches JSON

`profile: "generic"` benötigt das Objekt `generic`. Die [Klimakammer-Konfiguration](../examples/chamber.mock.json) verwendet `/air~1sensors/0/temp~0c` für das Feld `temp~c` im ersten Element von `air/sensors`.

- Pfade sind nichtleere JSON Pointer nach [RFC 6901](https://www.rfc-editor.org/rfc/rfc6901). Sie beginnen mit `/`, verwenden `~1` für Schrägstriche und `~0` für Tilden. Array-Indizes sind nullbasiert und dezimal ohne führende Null. Teilumfang: Zeiger auf das ganze Dokument, URI-Fragmente und der Array-Anfügeindex sind ausgeschlossen.
- `metrics` enthält je Zuordnung `id`, `name`, `path`, `type`, optional `unit` und `available_path`. `number` steht für eine endliche Zahl im Float64-Bereich. `integer` erwartet JSON-Ganzzahlschreibweise und den sicheren Bereich ±(2⁵³−1). `boolean` akzeptiert JSON-Bools. Numerische Einheiten sind leer, `%`, `W`, `mW`, `V`, `A`, `°C`, `B`, `s`, `Hz`, `rpm`, `Pa`, `hPa`, `ppm`, `mm`, `m` oder `lx`. Boolean hat keine Einheit. Das Mapping deklariert die Einheit der Eingabe.
- Fehlende Felder, falsche Indizes, Traversieren durch Skalare, unpassende Typen und Null machen die betreffende Metrik mit Diagnose im Snapshot unverfügbar. Optionale boolesche `available_path` können die gesamte Beobachtung oder eine einzelne Metrik zusätzlich sperren. Ein optionaler `mock_path` muss bei jeder Zeile zur konfigurierten Testidentität passen. Ohne diesen Pfad verantwortet der Betreiber die Klassifikation.
- `time_basis: "source_timestamp"` benötigt `timestamp_path` mit einem RFC-3339-Zeitstempel. Ein fehlender, fehlerhafter oder zukünftiger Zeitstempel ist ein Eingabefehler. `time_basis: "receive_time"` zählt ab Empfang der vollständigen Zeile und lässt `observed_at` leer. Gleiche Zeilen können bei Empfangsfrische neue Lebenszeichen sein. Diese Betriebsart kann eine erneute Zustellung und eine neue identische Messung nicht unterscheiden.
- Beide Zeitbezüge benötigen `stale_after_ms` zwischen 1 und 604800000. Der jeweilige Erzeuger bestimmt die Messrate. Die Bridge sendet den aktuellen Zustand ungefähr einmal pro Sekunde, daher können kurze Fristen zwischen zwei Publishes ablaufen.

## Asmond

`profile: "asmond"` verarbeitet den dokumentierten Envelope `recording_snapshot` mit beiden Schemas auf 1. Schema und Pflichtfelder werden geprüft. Additive Inhalte außerhalb der ausgewerteten Felder beeinflussen das Mapping nicht. Ein unbekanntes Mock-Flag reicht für einen Wartestatus, für verfügbare Werte ist ein passendes eindeutiges Flag erforderlich.

| ID | Aufgezeichneter Wert |
| --- | --- |
| `cpu_usage` | Host-CPU-Mittel in %, keine Prozess-CPU |
| `cpu_power`, `gpu_power` | Powermetrics-Werte von mW nach W |
| `soc_power`, `package_power` | Aufgezeichnete Gesamtleistung von mW nach W, anhand des ursprünglichen Labels SoC oder Package |
| `ram_used`, `ram_used_pct` | Aufgezeichnete RAM-Belegung in Bytes bzw. %, einschließlich bekannter Belegungsdefinition |
| `ram_pressure` | 100 minus von `memory_pressure` gemeldeter freier Anteil in %, kein nativer Pressure-Level |
| `cpu_temp`, `gpu_temp`, `max_temp` | Aufgezeichnetes CPU-/GPU-Mittel bzw. höchster Temperaturwert in °C |
| `battery_charge`, `battery_charging`, `battery_power`, `battery_temp` | Ladezustand in %, Ladeflag, Batterieleistung in W (negativ bei Entladung), Temperatur in °C |

Das Profil prüft Beobachtungs- und Quellenstatus, bekannte Subquellen einschließlich RAM-Lesestatus und die einzelnen Werte. Der Bridge-Deadline liegen das Asmond-Sample-Alter einschließlich Transitzeit und die ursprüngliche UTC-Zeit zugrunde. Ein beobachteter Rücksprung kann bei einer höheren originalen Sample-Sequenz weiterlaufen. Direkt wiederholte UTC-Zeitstempel und wiederverwendete Sequenzen verlängern die Verfügbarkeit nicht. Ein aktiver Stream-Cache für Leistung oder Temperaturen kann vor der gesamten Beobachtung ablaufen. Unabhängige SMC-/HID-Temperaturen können auch ohne Streamwert verfügbar sein. Prozesslisten, RSS, Namen, PIDs, Geräteinformationen, Aufnahmewege und freie Quelltexte gehören nicht zum exportierten Vertrag.

Beim Frischeabgleich ergänzen sich die lokal monotone Deadline und die UTC-Deadline. Ein Wegfall bleibt innerhalb des Prozesses wirksam. Zeitstempelbasierte Replay-Erkennung nach Prozessneustarts setzt plausible synchronisierte Uhren voraus. Sie speichert keine Historie über Prozessgrenzen hinweg.

## MQTT und HA

`mqtt.address` erwartet Host und Port. Normale Verbindungen brauchen `username_file` und `password_file`. Die Bridge liest je eine kurze Zeile aus einer regulären, dem ausführenden Konto gehörenden Datei mit Owner-only-Rechten. pipej prüft die Verzeichniskette und zusätzliche ACL-Freigaben auch für Zugangsdaten, gespeicherte Profile und den privaten Zustand des Quellenmanagers. Private Dateien und Verzeichnisse dürfen keine zusätzlichen ACL-Zugriffsrechte vergeben. Relative Konfigurations- und Credential-Pfade beziehen sich auf das Arbeitsverzeichnis. Standardmäßig gelten die System-Trust-Roots. Eine angegebene `ca_file` beschränkt das Vertrauen auf deren Zertifikate. Die reguläre CA-Datei und ihre Verzeichniskette müssen gegen fremde Änderungen geschützt sein. Leserechte wie `0644` sind zulässig. TLS prüft auch den Hostnamen. Die einzige Klartextoption `local_plaintext: true` verlangt `mock: true`, eine direkte Loopback-IP und Konfiguration ohne Zugangsdaten.

- Der Zustand steht unter `pipej/v1/{live|mock}/{device_id}/snapshot`. Er enthält `schema`, `state`, `time_basis`, `mock`, soweit bekannt Zeiten in UTC, und eine `metrics`-Map mit Typ, Einheit, Status, optionaler normierter Provenienz und Einzelwert. Nicht verfügbare Messwerte sind JSON-Null. Verbraucher prüfen `available` und die jeweilige `valid_until` gegen aktuelle Zeit. Der Will liefert den Zustand `disconnected` über dasselbe Topic.
- MQTT 5 mit sauberer Session und Session Expiry 0. Die Bridge wartet auf QoS-1-Bestätigung und verarbeitet einen Publish gleichzeitig. Zustand und Will sind flüchtig, mit Message Expiry von 1 s. Es gibt keine lokale Queue für Nachrichten während eines Ausfalls. Der nächste Publish nach Reconnect bildet nur den zu diesem Zeitpunkt gültigen Zustand ab. Der Backoff beginnt bei 1 s und steigt höchstens auf 30 s. Diagnosen sind redigiert und auf eine Netzwerkfehlermeldung pro 30 s begrenzt.
- Optionales `home_assistant` enthält `prefix` (üblich `homeassistant`) und `device_name`. Der einzige gespeicherte Publish ist `{prefix}/device/pipej_{live|mock}_{device_id}/config`. Bei Start, Reconnect und gedrosselt auf Birth-Nachrichten an `{prefix}/status` sendet die Bridge dieselbe Geräte-Discovery. Die HA-Templates prüfen die Gültigkeitsfrist bei Zustellung. Während eines Verbindungsabbruchs begrenzen Will und ein HA-eigener Ablauf von 5 s die Anzeige der früheren Werte. Diese 5 s sind ein Schutz für fehlende Nachrichten, unabhängig von der Quellenfrist. Thermik und Leistung erhalten passende HA-Geräteklassen.
- Für Asmond schlägt die Discovery eine Nachkommastelle für CPU-Auslastung, RAM-Anteil, Speicherdruck und Paket-, CPU- und GPU-Leistung vor. Die RAM-Belegung rechnet das Home-Assistant-Template in GiB um und schlägt eine Nachkommastelle vor. Diese Sensoren sind als aktuelle Messwerte für die Statistik gekennzeichnet. Die MQTT-Snapshots enthalten weiterhin die genauen Prozent- und Leistungswerte sowie RAM in Bytes.
- Für die ACL nur die ausgegebenen Publish-Topics erlauben und bei HA ausschließlich das exakte Status-Topic lesbar machen. Ein dediziertes Konto pro Instanz verwenden. Der Broker muss Eingangs-Pakete bis mindestens 64 KiB für maximal große Discovery-Konfigurationen annehmen. Die Bridge kündigt eine Empfangsgrenze von 16 KiB an. Paho vertraut dem Broker bei der Einhaltung dieser Grenze. Sie gilt deshalb gegenüber dem authentisierten, vertrauenswürdigen Broker und den dort erzwungenen Publisher-/Paketgrenzen.
- Vor einer Allowlist-Migration identische Geräte-ID und Metrik-ID für beibehaltene Entitäten verwenden. Für eine selektive Entfernung schreibt HA zuerst ein leeres Komponentenobjekt mit Plattformangabe für die zu entfernende Komponente auf die eigene Device-Discovery. Für die vollständige Außerbetriebnahme die Bridge stoppen und nur das exakte eigene Discovery-Topic mit leerem retained Payload löschen. Für etwaige ältere retained Messwerte nur das vorher dokumentierte, eigene Snapshot-Topic bereinigen. Vorgehen zunächst in einer Testinstanz verifizieren.

Das Eingabeformat verarbeitet nur vollständige newline-terminierte JSON-Objekte. Eine Zeile darf einschließlich Zeilenende höchstens 8 MiB umfassen. 24 Ebenen und 32.768 Knoten begrenzen die JSON-Struktur. Ungültiges UTF-8, doppelte Schlüssel, nicht darstellbare Zahlen und eine unvollständige letzte Zeile sind Fehler. Die Diagnosen enthalten Zeilennummern und Fehlerklassen, keine Nutzdaten.

## Umstieg von 0.1.0-dev.1

Ab 0.1.0-dev.2 lautet der MQTT-Namensraum `pipej/v1/`. Der Geräteanteil des Discovery-Topics sowie Client-, Geräte- und Entitätskennungen beginnen mit `pipej_`. Der Konfigurations- und Snapshot-JSON-Vertrag bleibt bei Schema 1. Für frühere Testkonfigurationen die MQTT-ACLs und Abonnements anhand von `pipej check FILE` anpassen. Home Assistant behandelt die neuen Kennungen als eigene Geräte und Entitäten. Falls ein früherer Test eine Discovery hinterlassen hat, gilt für dessen exaktes eigenes Topic das oben beschriebene Verfahren zur Außerbetriebnahme.
