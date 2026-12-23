# HSP-Bambu-Lab

Bambu-Lab-Plugin für HomeSphere. Es verbindet 3D-Drucker von Bambu Lab (X1, P1, A1, H2 …) im **LAN-Modus** und zeigt Druckstatus,
Fortschritt, Temperaturen, Lüfter, AMS-Spulen und Fehler. Licht, Pausieren, Fortsetzen, Abbrechen und die Druckgeschwindigkeit lassen
sich aus HomeSphere bedienen. Plugin-ID: `bambulab`. Die Verbindung geht entweder direkt zum Drucker (MQTT über TLS, Port 8883,
**lokal**), über die **Bambu-Cloud** (Anmeldung mit dem Bambu-Konto, siehe Abschnitt „Cloud“) oder **automatisch** (lokal zuerst, die
Cloud als Rückfall). Bestehende lokal eingerichtete Drucker laufen unverändert weiter.

## Was geprüft ist und was nicht

**Geprüft** (automatische Tests gegen Loopback-Attrappen, ohne echten Drucker): die MQTT-Verbindung über TLS mit Zertifikats-Pinning,
Anmeldung mit `bblp` und Zugangscode inklusive Fehlerfällen (falscher Code, falsche Seriennummer, geändertes Zertifikat, Verbindungsverlust),
das Zusammenführen von Teilmeldungen, die Abbildung auf Geräte-Funktionen, Befehle, Hinzufügen/Entfernen/Speichern, die Seite im
abgeschotteten Rahmen.

**Nicht gegen einen echten Drucker und nicht gegen die echte Bambu-Cloud geprüft** (aus öffentlichen Beschreibungen des Protokolls
umgesetzt, bitte beim ersten Einsatz beobachten). Die Cloud-Teile sind nur gegen Attrappen getestet (HTTP-Attrappe und Loopback-Broker);
siehe „Cloud“ für die Liste:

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
| Düse, Druckbett, Bauraum (je Ist und Ziel; Bauraum nur bei Modellen mit Sensor) | Temperatursensoren | Bauraum aus `chamber_temper` oder, wo der Drucker es dort meldet (z. B. P3C), aus `device.ctc.info.temp` (Istwert in den unteren 16 Bit) |
| Bauteil-, Zusatz-, Bauraumlüfter, Hotend-Lüfter | Sensoren in % | Hotend-Lüfter als Diagnose |
| AMS-Fächer und externe Spule | je Fach Material, Restmenge in %, Farbe (`#rrggbb`); dazu Restmenge in Gramm (`remain_g`, nur mit gültigem Wert) und Sorte (`tray_sub_brands`, nur wenn nicht leer) | Fächer erscheinen, sobald der Drucker sie meldet; Restmenge unbekannt bei Fremdspulen; die Funktionen für Gramm und Sorte erscheinen, sobald das Fach einmal einen gültigen Wert gemeldet hat |
| Eingebaute Filamenteinheit (AMS 3P, AMS 3H) | Fächer wie oben | Name „AMS 3P“ statt einer Zahl; der Typ steht in den unteren 4 Bit von `info` der Einheit, ersatzweise im Versionsmodul `n10a`/`n11a` mit Einheiten-ID. Die Schlüssel (`…_<ID>_<Fach>`) bleiben gleich |
| Aktiver AMS-Slot | Sensor mit Klartext (z. B. „AMS 1 · Slot 2“, Externe Spule, Keiner) | erscheint, sobald der Drucker den aktiven Slot meldet |
| AMS-Einheit: Feuchte-Index, Temperatur | Sensoren je AMS | Prozent (`humidity_raw`, neuere Firmware), sonst nur der Index 1–5 als Diagnose `ams<N>_humidity_index` ohne Deutung; Temperatur nur bei Wert über 0; nur, wenn die Einheit den Wert meldet |
| Fehler (HMS) und Störung | Sensor und Binärsensor | Codes als Text (mehrere mit „, “ getrennt), z. B. `0300_0100_0001_0001`; Fehler als Problem markiert und hervorgehoben; Erklärung im Bambu-Lab-Wiki |
| WLAN-Signal | Sensor, Diagnose | |
| Geschwindigkeit in Prozent | Sensor (`spd_mag`) | nur, wenn gemeldet |
| Düsentyp, Düsendurchmesser | Sensoren (`nozzle_type`, `nozzle_diameter`) | wie gemeldet (z. B. „HS01-0.4“), nur wenn gemeldet |
| Platte im Auftrag | Sensor, Diagnose (`plate_idx`) | `plate_cnt` wird nicht gelesen: seine Bedeutung ist in der Referenz nicht belegt |
| Firmware | Sensor, Diagnose | `sw_ver` des Moduls `ota` aus `get_version` |
| Firmware-Update verfügbar | Binärsensor, Diagnose | `upgrade_state.new_version_state`: 1 ja, 2 nein, sonst unbekannt |
| Tür | Binärsensor (an = offen) | Bit `0x00800000` von `stat`; nur H2-Reihe, P3C/H3C, P2S und X2D (ha-bambulab: Türsensor) und nur, wenn das Modell bekannt ist |
| Überwachung: Spaghetti-Erkennung, Erste-Schicht-Prüfung, Druckplatten-Marker, Drucküberwachung | Binärsensoren, Diagnose, nur lesend | Schalter im Objekt `xcam` |
| Arbeitslicht | Binärsensor, Diagnose, nur lesend | Knoten `work_light`; „an“ nur bei Modus `on` (der Modus `flashing` zählt als aus). ha-bambulab kennt kein Kommando dafür |
| USB-Speicher frei | Sensor in GiB, Diagnose | `device.cam.tl_external_free_kb`, nur wenn `device.storage` ein USB-Gerät auflistet |
| Hotend 1 … n (Hotend-Rack / Werkzeugwechsler: H2C, H3C, P3C) | je Hotend ein Text („HS01 0,4 mm“, „leer“, mit „(aktiv)“ beim eingesetzten) und als Diagnose der Verschleiß (`wear`, ohne Einheit) | aus `device.nozzle.info`; Rack-Slots haben die IDs ab 16. Aktiv: H2C laut `tar_id`, Werkzeugwechsler an der Meldung mit `addr_id` und Live-ID unter 16 |
| Kammerlicht | Schalter | |
| Pausieren, Fortsetzen, **Stopp** | Tasten | Stopp bricht den Druck unwiderruflich ab; der Name enthält den Hinweis, vorher zu bestätigen |
| Druckgeschwindigkeit | Auswahl | Leise, Standard, Sport, Ludicrous |
| Kamera | Kamera (Live-Video) | siehe Abschnitt Kamera |
| Live-Ansicht: Kamera | Auswahl | nur, wenn der Drucker mehr als eine Kamera für die Live-Ansicht meldet (Hauptkamera, BirdsEye-Kamera) |

Neue Funktionen erscheinen nur, wenn der Drucker das jeweilige Feld meldet. Bestehende Schlüssel und Werte ändern sich nicht; nur Anzeigenamen
können sich ändern (z. B. „AMS 3P, Fach 1“ statt „AMS 34, Fach 1“).

Namen folgen der Systemsprache (de/en). Die Geräte-ID hängt nur an der Seriennummer: Umbenennen oder eine neue IP ändern nichts an Verlauf
und Raumzuordnung.

## Modell und Firmware

Nach dem Verbinden fragt das Plugin (lokal wie über die Cloud) mit `get_version` die Module ab. Kennt der Drucker noch kein Modell (nicht
gefunden oder nur der Platzhalter „Bambu-Lab-Drucker“), wird es aus dem Produktnamen des Moduls `ota` übernommen („Bambu Lab P3C“ → P3C),
dauerhaft in `printers.json` gespeichert und das Gerät neu gemeldet. Ein bereits bekanntes Modell wird nie ersetzt. Das Plugin kennt die
Produktnamen A1, A1 mini, A2L, P1P, P1S, P2S, P3C, H2C, H3C, H2D, H2D Pro, H2S und X2D (wie ha-bambulab); alles andere bleibt unbekannt.

## Diagnose

Auf der Übersichtsseite hat jeder Drucker eine Taste **Diagnose**. Sie öffnet ein Fenster mit dem zusammengeführten Meldungsobjekt `print`,
den Filamenteinheiten (`ams`) und der letzten `get_version`-Antwort als JSON, zum Prüfen und für Fehlerberichte; **Alles markieren** wählt den
ganzen Text aus (die Zwischenablage-Schnittstelle steht im abgeschotteten Rahmen nicht zur Verfügung, kopiert wird mit Strg+C). Hinter der
Taste steckt die Administratoraktion `raw` (Nutzlast `{"serial": "…"}`).

Private Werte werden vorher durch `**REDACTED**` ersetzt: Texte unter Schlüsseln, deren Name `url`, `sn`, `serial`, `tutk`, `uuid`, `uid`,
`token`, `code`, `password`, `ip`, `ssid`, `mac`, `user`, `file`, `subtask_name`, `path` oder `oss` enthält, Texte und Zahlen unter
`task_id`, `subtask_id`, `project_id`, `profile_id`, `design_id`, `model_id` und `job_id`, Zahlen unter `ip`/`…_ip`/`uid`, jeder Text mit
`://` und jeder Text, der Seriennummer, Zugangscode oder Adresse des Druckers enthält. Es werden nur Blattwerte ersetzt, Objekte wie `ipcam`
bleiben sichtbar. Unverändert bleiben die Werte `0`, `N/A`, `enable`, `disable` und leere Texte (so ist erkennbar, ob die Kamera-Adresse
`disable` ist); `gcode_state` und ähnliche Schlüssel mit „gcode“ zählen nicht als `code`. Die Antwort ist auf 256 KiB begrenzt: bei
größeren Berichten fehlen die größten Einträge von `print`, `omitted` nennt sie. Wer das Ergebnis weitergibt, sollte es trotzdem kurz
durchsehen.

## Kamera

Das Plugin stellt die Kamera des Druckers als Live-Video bereit (bei P1/A1 aus Einzelbildern, siehe unten; dort gibt es auch ein Standbild).

- Voraussetzung: am Drucker ist „LAN Only Liveview“ eingeschaltet (Einstellungen › Netzwerk). Sonst meldet der Drucker `rtsp_url: disable`; die Kamera erscheint dann als nicht verfügbar mit diesem Hinweis.
- Braucht den lokalen Zugang (Adresse, Zugangscode und gespeichertes Zertifikat); über welchen Weg der Status gerade kommt, ist egal. Bei einem nur über die Cloud eingerichteten Drucker wird er automatisch eingerichtet (siehe unten); bis dahin steht an der Kamera, was fehlt.
- **Automatische Einrichtung für Cloud-Drucker** (wie bei ha-bambulab): Die Cloud-Geräteliste liefert den Zugangscode (`dev_access_code`), der Statusbericht die LAN-Adresse des Druckers (`print.net.info[].ip`; nur private IPv4-Adressen werden akzeptiert). Sobald beides vorliegt, prüft das Plugin den Drucker einmal lokal (Seriennummer und Zugangscode müssen stimmen) und speichert Adresse, Zugangscode und das dabei gezeigte Zertifikat (danach gepinnt). Bei diesem ersten Verbinden muss das Zertifikat von Bambu Lab signiert sein (Zertifikate in `certs/`, aus ha-bambulab bzw. Bambu Studio); sonst wird der Zugangscode nicht gesendet und es bleibt beim manuellen Weg. Der Zugangscode liegt dann wie bei lokal eingerichteten Druckern im Datenverzeichnis des Plugins (`printers.json`, Modus 0600); er erscheint in keiner Aktionsantwort und in keinem Log. Der Modus bleibt „Cloud“: der Status kommt weiter über die Cloud, nur die Kamera nutzt den lokalen Zugang. Das Plugin versucht es im Hintergrund, höchstens einmal je Drucker gleichzeitig, nach einem Fehlschlag frühestens nach 10 Minuten, nach 5 Fehlschlägen in Folge nur noch stündlich. Ist der Drucker aus dem Plugin-Netz nicht erreichbar, bleibt es beim Hinweis an der Kamera; dann hilft der manuelle Weg („Gerät hinzufügen“, Zugangscode vom Display). Meldet der Drucker später eine andere Adresse, wird sie nach erfolgreicher Prüfung mit dem gespeicherten Zertifikat übernommen. Beim Abmelden von der Cloud bleiben die lokalen Daten erhalten, beim Entfernen des Druckers werden sie gelöscht.
- Unterstützt sind die Modelle, die eine RTSPS-Adresse melden (X1, H2, P2S, P2-Reihe), und die Reihen P1 und A1 (P1P, P1S, A1, A1 mini, A2L): sie haben keinen RTSP-Stream, sondern liefern JPEG-Einzelbilder über TLS auf TCP-Port 6000 (Anmeldung mit `bblp` und Zugangscode, wie bei ha-bambulab). Das Plugin hält dafür eine Verbindung, solange jemand zusieht, und gibt dem Kern einen MJPEG-Strom auf einem Loopback-Port (nicht erratbarer Pfad, höchstens 4 Zuschauer); auch ein Standbild (Snapshot) wird daraus geliefert. Das Zertifikat wird wie beim RTSP-Tunnel gegen den gespeicherten Fingerabdruck geprüft. Dieser Weg ist nur gegen einen Testserver geprüft, nicht gegen echte P1/A1-Hardware.
- Das Plugin öffnet dafür einen Tunnel nur auf `127.0.0.1` (höchstens 4 gleichzeitige Verbindungen), der zum Drucker per TLS mit dem gespeicherten Zertifikats-Fingerabdruck verbindet. Der Zugangscode steckt nur in der internen Stream-Adresse für den Kern und wird nicht geloggt.
- Eine zweite Kamera (z. B. BirdsEye) erscheint nur dann als Auswahl „Live-Ansicht: Kamera“, wenn der Drucker sie für die Live-Ansicht meldet (`support_liveview_cams`).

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

## Cloud

Zusätzlich zum lokalen Weg kann das Plugin Drucker über das **Bambu-Konto** erreichen: Anmeldung am Konto, Geräteliste aus der Cloud, Zustände
und Befehle über den Cloud-MQTT-Broker. Das braucht weder den Zugangscode noch dass der Drucker im selben Netz steht.

### Einrichtung

1. In HomeSphere: **Gerät hinzufügen → „Bambu-Lab-Drucker hinzufügen“ → Reiter „Über die Bambu-Cloud“**.
2. Region wählen (Welt oder China), E-Mail-Adresse und Passwort des Bambu-Kontos eintragen, **Anmelden**. Je nach Konto fragt Bambu danach
   nach einem **Bestätigungscode** (per E-Mail, in China auch SMS) oder einem **2FA-Code** der Authentifizierungs-App. Konten, die über Google,
   Apple oder Facebook angelegt wurden, haben kein Passwort: Passwortfeld leer lassen, der Code kommt per E-Mail. Kommt kein Code an,
   hilft **Neuen Code anfordern**.
3. Alternativ **Zugangstoken einfügen**, falls die Anmeldung mit Passwort bei diesem Konto nicht geht (z. B. weil die Bambu-Seite
   Anfragen von Programmen blockiert).
4. Danach erscheinen die Drucker des Kontos; **Hinzufügen** legt einen Drucker an, der nur über die Cloud erreicht wird.
5. Lokalen Zugang nachtragen (für Kamera und lokale Verbindung): im Reiter für die Netzwerksuche denselben Drucker wählen und den
   Zugangscode vom Display eingeben. Gerät, Name und Verlauf bleiben; der Modus wird „automatisch“.
5. Auf der Übersichtsseite (Verwaltung → Erweiterungen → Plugins → Bambu Lab) zeigt der Abschnitt „Bambu-Cloud“ den Anmeldestand und bietet
   **Abmelden**; die Spalte „Verbindung“ wählt je Drucker **Lokal**, **Cloud** oder **Automatisch**. Ein lokal eingerichteter Drucker
   lässt sich so auf Cloud oder Automatisch umstellen (Adresse, Zugangscode und Zertifikat bleiben gespeichert, man kann zurück). Ein
   reiner Cloud-Drucker hat keine lokalen Daten; für Lokal oder Automatisch ihn zuerst entfernen und im Reiter „Im Netzwerk“ neu
   hinzufügen (dort gibt es die Option „Automatisch“; Geräte-ID und damit Verlauf bleiben gleich, da sie nur an der Seriennummer hängt).

### Verbindungsarten

- **Lokal**: wie bisher.
- **Cloud**: Verbindung zum Broker der Region (`us.mqtt.bambulab.com` bzw. `cn.mqtt.bambulab.com`, Port 8883) mit Benutzer-ID und Token, TLS mit
  normaler Zertifikatsprüfung gegen die System-Zertifikate (kein Pinning, keine abgeschaltete Prüfung). Pro Drucker wird
  `device/<Seriennummer>/report` abonniert, `get_version` und `pushall` gesendet; Zustände und Fähigkeiten sind dieselben wie lokal.
  Die Cloud meldet zusätzlich, wenn der Drucker selbst offline geht; die Funktionen sind dann „Drucker ist offline (laut Bambu-Cloud)“.
  Den vollen Status fordert das Plugin über die Cloud höchstens alle 2 Minuten an.
- **Automatisch**: lokal zuerst; ist der Drucker lokal nicht erreichbar, wird die Cloud genutzt, und alle 5 Minuten prüft das Plugin, ob der
  lokale Weg wieder geht, und wechselt dann zurück.

### Was geht und was nicht

- **Lesen** funktioniert über die Cloud immer (bei Druckern, die mit der Cloud verbunden sind).
- **LAN-Only-Drucker** (reiner LAN-Modus) sind über die Cloud **nicht erreichbar**; sie tauchen in der Kontoliste auf, bleiben aber offline.
- **Befehle** (Licht, Pause, Fortsetzen, Stopp, Geschwindigkeit) werden wie lokal gesendet. Neuere Firmware verlangt mit der
  „Autorisierungskontrolle“ **signierte** Befehle (erkennbar an `print.fun` Bit `0x20000000` bzw. `print.flag3` Bit `0x10`). Das Plugin
  **signiert nicht** und versucht es nicht zu umgehen: Meldet der Drucker die Sperre, erscheinen die Bedienelemente über die Cloud als
  „nicht verfügbar“ mit der Erklärung, und Befehle werden mit dem Fehlercode `control_locked` abgelehnt. Abhilfe laut Bambu: Drucker im
  LAN-Modus mit Entwicklermodus betreiben (dann lokal steuern).
- **Inoffizielle Schnittstelle**: Bambu dokumentiert Anmeldung und Cloud-Schnittstelle nicht; sie kann sich jederzeit ändern oder Anfragen
  von Programmen blockieren (Cloudflare). Dann meldet die Seite „Die Bambu-Cloud hat die Anfrage blockiert“; der Weg „Token einfügen“
  und der lokale Weg bleiben.
- **Anmeldung abgelaufen**: Lehnt die Cloud das Token ab oder ist es laut Token abgelaufen, sind die Cloud-Drucker „nicht verfügbar“ mit
  dem Grund „Anmeldung abgelaufen“, Befehle liefern `auth_failed`, die Übersichtsseite zeigt einen Hinweis, und das Plugin versucht es
  **nicht** erneut, bis neu angemeldet wurde (danach verbinden sich die Drucker von selbst). Ein Erneuerungsweg (Refresh-Token) ist in der
  Referenz nicht zu finden; es gibt deshalb nur die neue Anmeldung.
- Die Geräteliste wird höchstens alle 30 Sekunden (und gewöhnlich nur alle 5 Minuten) bei der Cloud angefragt; Zustände kommen nur per MQTT.
- Je Region ein Konto; Anmeldeversuche sind auf 6 je 10 Minuten begrenzt.

### Nicht gegen die echte Cloud geprüft

Alles an der Cloud ist bisher nur gegen Attrappen getestet. Insbesondere offen: ob die Anmeldeendpunkte und Felder heute noch so
antworten wie in der Referenz; ob Bambu den Bestätigungscode nach dem Passwort selbst verschickt (die Referenz fordert ihn dort nicht
an; dafür gibt es „Neuen Code anfordern“); der SMS-Weg und die Region China; der 2FA-Weg über die Webseite (CSRF-Cookie; bei Fehlern
fällt das Plugin wie die Referenz auf einen Code per E-Mail zurück); ob Cloudflare Anfragen dieses Programms zulässt (die Referenz nutzt
Browser-Nachahmung); die Lebensdauer des Tokens und mit welchem Code der Broker ein abgelaufenes Token ablehnt (angenommen: „falscher
Benutzername oder Passwort“/„nicht autorisiert“); das Verhalten bei der Autorisierungssperre über die Cloud; die `client.connected`/
`client.disconnected`-Ereignisse des Brokers.

### Datenschutz: was gespeichert wird

- **Gespeichert** wird in `cloud.json` im Datenverzeichnis des Plugins (atomar geschrieben, Rechte `0600`): das **Zugangstoken**, die
  **Benutzer-ID** (`u_<Zahl>`, für den MQTT-Benutzernamen), die **Region**, die E-Mail-Adresse zur Anzeige und der Ablauf laut Token.
- **Nie gespeichert**: das Passwort (es steht nur in der einen Anmeldeanfrage an Bambu und wird danach verworfen), Codes, die Zugangscodes der
  Drucker aus der Cloud-Liste (die Antwort enthält sie, das Plugin liest sie nicht).
- Token und Passwort stehen **nie** in Logs, Fehlertexten, Zuständen, Funktionen, Aktionsergebnissen oder Diagnosen. Die Seite bekommt nur
  „angemeldet ja/nein, Konto, Region, Ablauf“.
- **Abmelden** löscht `cloud.json` und trennt alle Cloud-Verbindungen. Das Token bleibt bei Bambu gültig, bis es abläuft; wer es sofort
  entwerten will, ändert das Passwort im Bambu-Konto.
- Die Cloud-Hosts sind im Code fest (`api.bambulab.com`/`bambulab.com` bzw. `.cn`); es gibt keine frei einstellbare Adresse. Weiterleitungen
  werden nicht befolgt, Antworten sind auf 1 MiB und 15 Sekunden begrenzt, alle Angaben der Cloud (Seriennummern, Namen) werden geprüft.

Die Abläufe (Anmeldung, Bestätigungscode, 2FA, Geräteliste, Broker) sind nach dem öffentlichen Quelltext von
[greghesp/ha-bambulab](https://github.com/greghesp/ha-bambulab) (MIT, `pybambu/bambu_cloud.py`, `bambu_client.py`, `const.py`) in Go neu
gebaut; Code wurde nicht übernommen. Eine Ausnahme sind Daten: die Klartexte der HMS-Codes (`hms_error_text/hms_de.json.gz` und `hms_en.json.gz`) stammen unverändert aus `pybambu/hms_error_text` (MIT, Lizenztext in `hms_error_text/LICENSE`) und werden nur für die Systemsprache und erst bei Bedarf geladen.

## Sicherheit

- Der **Zugangscode** wird in `printers.json` im Datenverzeichnis des Plugins gespeichert (atomar geschrieben, Rechte `0600`), weil er für
  jede Verbindung gebraucht wird. Er steht nie im Log, in Fehlermeldungen, Funktionen, Attributen oder Aktionsergebnissen. Ein Konto-Passwort
  wird nie abgefragt.
- Das Cloud-Token wird wie der Zugangscode behandelt (siehe „Cloud → Datenschutz“); das Konto-Passwort wird nie gespeichert.
- Alle Aktionen und Seiten sind nur für Administratoren. Wer eine Taste bedienen darf, kann den laufenden Druck pausieren oder abbrechen:
  die Tasten entsprechend in den Rechten absichern.
- Die Netzwerksuche lauscht nur auf Schnittstellen mit privaten IPv4-Adressen (keine Docker-/VM-/VPN-Schnittstellen) und nimmt nur
  Ankündigungen von privaten IPv4-Absendern an; als Adresse zählt der Absender, nicht eine Angabe im Text. Höchstens 64 Drucker je Suche.
- Jede Verbindung hat Zeitgrenzen; Meldungen über 1 MiB werden verworfen.
- Im Log steht nur bei einer Zustandsänderung etwas (Verbindung verloren, Zugangscode abgelehnt, wieder verbunden), nie bei jedem Versuch.

## Ablauf

- Nach dem Verbinden fordert das Plugin den vollen Status an (`pushall`) und danach alle `refresh_minutes` Minuten wieder. Dazwischen schickt
  der Drucker Änderungen selbst; die Serien P1 und A1 senden nur Teilmeldungen, die das Plugin zusammenführt (verschachtelte Objekte wie `device`, `xcam` oder
  `upgrade_state` Feld für Feld, Listen und einzelne Werte werden ersetzt; die Hotends und die AMS-Fächer werden gesondert gesammelt).
- Nach einem Befehl wird der Status sofort und nach 2 Sekunden noch einmal angefordert.
- Mit dem ersten `pushall` sendet das Plugin auf jeder Verbindung (lokal und Cloud) auch `get_version`; über die Cloud wird der volle Status
  höchstens alle 2 Minuten angefordert.
- Bricht die Verbindung ab, versucht das Plugin es mit wachsendem Abstand (2 s bis 2 min) erneut; die Funktionen sind dann „nicht
  erreichbar“. Nach mehreren vergeblichen Versuchen sucht es den Drucker per Seriennummer im Netz und übernimmt eine neue IP-Adresse.
- Beim Beenden wird die Verbindung sauber geschlossen.

## Docker und Netzwerk

Die Suche nutzt Multicast und funktioniert nur mit **Host-Netzwerk** (`network_mode: host`; unter Docker Swarm nicht verfügbar) und im
selben Netz wie der Drucker. Sonst Seriennummer und IP-Adresse von Hand eintragen: das Verbinden selbst braucht nur Routing zum Drucker,
Port 8883. Die Cloud braucht nur ausgehendes HTTPS (443) und MQTT über TLS (8883) zu den Bambu-Hosts.

## Grenzen

- Cloud: inoffizielle Schnittstelle, nicht gegen die echte Cloud geprüft, kein LAN-Only, keine Signierung der Befehle. Kein Kamerabild über die Cloud selbst (die Kamera nutzt den lokalen Zugang, der für Cloud-Drucker automatisch eingerichtet wird), kein Druckstart, keine Temperatur- oder Lüftersteuerung, kein Dateizugriff.
- HMS-Meldungen und Druckfehler erscheinen mit Code und (soweit bekannt) Klartext in Deutsch oder Englisch (Systemsprache); der Text der Meldung mit dem höchsten Schweregrad steht in `hms_text`, weitere Meldungen nur als Code im Feld „Fehler (HMS)“. Unbekannte Codes erscheinen ohne Text.
- Nicht gelesen werden: die Einheit des `wear`-Werts der Hotends, `plate_cnt`, die Belegung des internen Speichers (`device.storage` hat keine belegte Einheit).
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

Die Tests brauchen nur Loopback und kontaktieren nie echte Bambu-Server: ein kleiner MQTT-Broker über TLS im Test steht für den Drucker und
für den Cloud-Broker, eine `httptest`-Attrappe für die Cloud-HTTP-Schnittstelle (Anmeldung direkt, mit Code, mit 2FA, falsches Passwort,
abgelaufenes Token, Geräteliste), die Netzwerksuche wird mit gefälschten Datagrammen geprüft. Broker-Adresse und vertrauenswürdige
Zertifikate der Cloud-Verbindung lassen sich nur im Test überschreiben, nicht über die Konfiguration. Abhängigkeit: `github.com/eclipse/paho.mqtt.golang` (EPL-2.0 oder BSD-3-Clause, gepflegt, auch vom Kern genutzt).

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen.
3. Der Workflow `.github/workflows/release.yml` baut den Kern (Stand `v0.8.2`, für `market pack`), testet, paketiert für linux/amd64,
   linux/arm64 und darwin/arm64 und legt das GitHub-Release an.

## Logo

Das Logo (`plugin/ui/logo.svg`) stammt von [Simple Icons](https://simpleicons.org) (CC0). Die Marke gehört ihrem jeweiligen Inhaber; die Nutzung des Logos bedeutet keine Verbindung zum Inhaber.
