# HSP-Bambu-Lab

Bambu-Lab-Plugin für HomeSphere. Es verbindet 3D-Drucker von Bambu Lab (X1, P1, A1, H2 …) im **LAN-Modus** und zeigt Druckstatus,
Fortschritt, Temperaturen, Lüfter, AMS-Spulen und Fehler. Licht, Pausieren, Fortsetzen, Abbrechen und die Druckgeschwindigkeit lassen
sich aus HomeSphere bedienen. Plugin-ID: `bambulab`. Die Verbindung geht direkt zum Drucker (MQTT über TLS, Port 8883); eine
Bambu-Cloud ist nicht beteiligt.

## Was geprüft ist und was nicht

**Geprüft** (automatische Tests gegen Loopback-Attrappen, ohne echten Drucker): die MQTT-Verbindung über TLS mit Zertifikats-Pinning,
Anmeldung mit `bblp` und Zugangscode inklusive Fehlerfällen (falscher Code, falsche Seriennummer, geändertes Zertifikat, Verbindungsverlust),
das Zusammenführen von Teilmeldungen, die Abbildung auf Geräte-Funktionen, Befehle, Hinzufügen/Entfernen/Speichern, die Seite im
abgeschotteten Rahmen.

**Nicht gegen einen echten Drucker geprüft** (aus öffentlichen Beschreibungen des Protokolls umgesetzt, bitte beim ersten Einsatz
beobachten):

- Namen und Werte der Meldungsfelder (`gcode_state`, `mc_percent`, `stg_cur`, `ams`, `hms` …) und der Befehle (`pushall`, `ledctrl`,
  `pause`/`resume`/`stop`, `print_speed`),
- die Netzwerksuche per SSDP (Gruppe 239.255.255.250, UDP-Port 2021 und 1990, Kopfzeilen `DevModel.bambu.com` usw.),
- die Zuordnung der Modellkennungen zu Produktnamen (bei unbekannter Kennung steht nur „Bambu <Ziffern>“),
- die Umrechnung der Lüfterwerte (Skala 0–15 auf Prozent),
- neuere Firmware-Stände mit zusätzlicher Freigabe für Fremdsoftware („Authorization control“ / Entwicklermodus): Befehle können dann
  abgelehnt werden, das Lesen funktioniert weiter.

## Funktionen je Drucker

| Funktion | Art | Hinweis |
|---|---|---|
| Verbunden | Binärsensor (Konnektivität) | Verbindung des Plugins zum Drucker |
| Druckstatus | Sensor mit Klartext | Bereit, Vorbereitung, Druckt, Pausiert, Fertig, Fehlgeschlagen |
| Druckphase | Sensor mit Klartext | z. B. Nivellierung, Hotend heizt, Filamentwechsel |
| Fortschritt, Restzeit, aktuelle/gesamte Schicht, Dateiname | Sensoren | Restzeit in Minuten |
| Düse, Druckbett, Bauraum (je Ist und Ziel; Bauraum nur bei Modellen mit Sensor) | Temperatursensoren | |
| Bauteil-, Zusatz-, Bauraumlüfter, Hotend-Lüfter | Sensoren in % | Hotend-Lüfter als Diagnose |
| AMS-Fächer und externe Spule | je Fach Material, Restmenge in %, Farbe (`#rrggbb`) | Fächer erscheinen, sobald der Drucker sie meldet; Restmenge unbekannt bei Fremdspulen |
| Aktiver AMS-Slot | Sensor mit Klartext (z. B. „AMS 1 · Slot 2“, Externe Spule, Keiner) | erscheint, sobald der Drucker den aktiven Slot meldet |
| AMS-Einheit: Feuchte-Index, Temperatur | Sensoren je AMS | Prozent (`humidity_raw`, neuere Firmware), sonst nur der Index 1–5 als Diagnose `ams<N>_humidity_index` ohne Deutung; Temperatur nur bei Wert über 0; nur, wenn die Einheit den Wert meldet |
| Fehler (HMS) und Störung | Sensor und Binärsensor | Codes als Text (mehrere mit „, “ getrennt), z. B. `0300_0100_0001_0001`; Fehler als Problem markiert und hervorgehoben; Erklärung im Bambu-Lab-Wiki |
| WLAN-Signal | Sensor, Diagnose | |
| Kammerlicht | Schalter | |
| Pausieren, Fortsetzen, **Stopp** | Tasten | Stopp bricht den Druck unwiderruflich ab; der Name enthält den Hinweis, vorher zu bestätigen |
| Druckgeschwindigkeit | Auswahl | Leise, Standard, Sport, Ludicrous |

Namen folgen der Systemsprache (de/en). Die Geräte-ID hängt nur an der Seriennummer: Umbenennen oder eine neue IP ändern nichts an Verlauf
und Raumzuordnung.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-Bambu-Lab` eintragen. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

1. **LAN-Modus am Drucker einschalten** (Einstellungen → WLAN bzw. Netzwerk → „LAN-Modus“). Dort steht auch der **Zugangscode**
   (8 Zeichen).
2. In HomeSphere: **Gerät hinzufügen → „Bambu-Lab-Drucker hinzufügen“**. Das Plugin hört auf die Ankündigungen der Drucker im Netzwerk und
   listet sie; Drucker auswählen, Zugangscode eingeben, **Hinzufügen** (oder Enter im Feld).
3. Wird nichts gefunden (z. B. anderes Netz oder Docker ohne Host-Netzwerk): unter „Weitere Angaben“ die Seriennummer und optional
   IP-Adresse und Name eintragen. Mit Seriennummer ohne Adresse sucht das Plugin die Adresse selbst.

Mehrere Drucker sind möglich (höchstens 32). Die **Übersichtsseite** (Verwaltung → Erweiterungen → Plugins → Bambu Lab) listet die Drucker
nach Name mit Modell, Seriennummer, Adresse, Verbindung, Status und Zertifikat und bietet **Entfernen**.

Einstellungen: `scan_seconds` (Dauer der Netzwerksuche, 3–30, Standard 8) und `refresh_minutes` (wie oft der volle Status angefordert wird,
1–60, Standard 5). Sie gelten sofort.

### Beim Hinzufügen

Das Plugin verbindet sich einmal, prüft damit Zugangscode und Seriennummer und **merkt sich den SHA-256-Fingerabdruck des Zertifikats**, das
der Drucker vorlegt (er wird nach dem Hinzufügen angezeigt). Das Zertifikat stammt von Bambu Labs eigener Zertifizierungsstelle und lässt sich
nicht gegen Systemzertifikate prüfen; deshalb gilt ab dann der gemerkte Fingerabdruck. Das ist „Trust on first use“: Beim allerersten
Verbinden wird der Zugangscode an das Gerät gesendet, das unter der Adresse antwortet. Im eigenen Heimnetz ist das üblich, in einem
unsicheren Netz sollte man den Drucker nicht dort hinzufügen. Ändert sich das Zertifikat später (z. B. nach einem Firmware-Update), meldet
das Plugin „Zertifikat hat sich geändert“ und verbindet sich nicht mehr; dann den Drucker entfernen und neu hinzufügen.

### Cloud

Eine Anmeldung über das Bambu-Konto (Cloud) ist **nicht** umgesetzt: es gibt keine offiziell dokumentierte Schnittstelle dafür, und die
Anmeldung verlangt je nach Konto Bestätigungscodes. Das Plugin arbeitet nur lokal im LAN-Modus.

## Sicherheit

- Der **Zugangscode** wird in `printers.json` im Datenverzeichnis des Plugins gespeichert (atomar geschrieben, Rechte `0600`), weil er für
  jede Verbindung gebraucht wird. Er steht nie im Log, in Fehlermeldungen, Funktionen, Attributen oder Aktionsergebnissen. Ein Konto-Passwort
  wird nie abgefragt.
- Alle Aktionen und Seiten sind nur für Administratoren. Wer eine Taste bedienen darf, kann den laufenden Druck pausieren oder abbrechen:
  die Tasten entsprechend in den Rechten absichern.
- Die Netzwerksuche lauscht nur auf Schnittstellen mit privaten IPv4-Adressen (keine Docker-/VM-/VPN-Schnittstellen) und nimmt nur
  Ankündigungen von privaten IPv4-Absendern an; als Adresse zählt der Absender, nicht eine Angabe im Text. Höchstens 64 Drucker je Suche.
- Jede Verbindung hat Zeitgrenzen; Meldungen über 1 MiB werden verworfen.
- Im Log steht nur bei einer Zustandsänderung etwas (Verbindung verloren, Zugangscode abgelehnt, wieder verbunden), nie bei jedem Versuch.

## Ablauf

- Nach dem Verbinden fordert das Plugin den vollen Status an (`pushall`) und danach alle `refresh_minutes` Minuten wieder. Dazwischen schickt
  der Drucker Änderungen selbst; die Serien P1 und A1 senden nur Teilmeldungen, die das Plugin zusammenführt.
- Nach einem Befehl wird der Status sofort und nach 2 Sekunden noch einmal angefordert.
- Bricht die Verbindung ab, versucht das Plugin es mit wachsendem Abstand (2 s bis 2 min) erneut; die Funktionen sind dann „nicht
  erreichbar“. Nach mehreren vergeblichen Versuchen sucht es den Drucker per Seriennummer im Netz und übernimmt eine neue IP-Adresse.
- Beim Beenden wird die Verbindung sauber geschlossen.

## Docker und Netzwerk

Die Suche nutzt Multicast und funktioniert nur mit **Host-Netzwerk** (`network_mode: host`; unter Docker Swarm nicht verfügbar) und im
selben Netz wie der Drucker. Sonst Seriennummer und IP-Adresse von Hand eintragen: das Verbinden selbst braucht nur Routing zum Drucker,
Port 8883.

## Grenzen

- Nur LAN-Modus, keine Cloud. Keine Kamera, kein Druckstart, keine Temperatur- oder Lüftersteuerung, kein Dateizugriff.
- Fehler erscheinen als Code (HMS), nicht als erklärender Text; es gibt keine eingebaute Codeliste.
- Der Drucker erlaubt nur wenige gleichzeitige Verbindungen; neben dem Plugin sollten nicht mehrere weitere Programme verbunden sein.
- Höchstens 32 Drucker.

## Entwicklung

```bash
make test                                   # go test ./...
make check SMARTHOME=/pfad/zu/smarthome     # baut und lässt den Kern das Paket prüfen (market pack)
make package SMARTHOME=/pfad/zu/smarthome   # dist/bambulab-<version>-<os>-<arch>.tar.gz
```

Lokal baut das Plugin gegen das SDK in einem Checkout von HomeSphere. Dafür eine `go.work` anlegen (sie ist nicht im Repo):

```
go 1.27

use .

replace github.com/Code-Sphere-Development/HomeSphere/sdk/go => /pfad/zu/HomeSphere/sdk/go
```

Die Tests brauchen nur Loopback: ein kleiner MQTT-Broker über TLS im Test steht für den Drucker, die Netzwerksuche wird mit gefälschten
Datagrammen geprüft. Abhängigkeit: `github.com/eclipse/paho.mqtt.golang` (EPL-2.0 oder BSD-3-Clause, gepflegt, auch vom Kern genutzt).

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen.
3. Der Workflow `.github/workflows/release.yml` baut den Kern (Stand `v0.8.2`, für `market pack`), testet, paketiert für linux/amd64,
   linux/arm64 und darwin/arm64 und legt das GitHub-Release an.

## Logo

Das Logo (`plugin/ui/logo.svg`) stammt von [Simple Icons](https://simpleicons.org) (CC0). Die Marke gehört ihrem jeweiligen Inhaber; die Nutzung des Logos bedeutet keine Verbindung zum Inhaber.
