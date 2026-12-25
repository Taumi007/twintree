# twintree

Findet doppelte und ähnliche Ordnerbäume, zum Beispiel auf einer NAS, auf der
sich über die Jahre mehrere Kopien derselben Ordner angesammelt haben, teils
mit unterschiedlichen Versionsständen.

- Verglichen wird **nur der Inhalt**, nie das Datum (kopierte Dateien haben
  oft nicht mehr ihre ursprünglichen Zeitstempel).
- Läuft auf **Windows, macOS und Linux** (auch direkt auf einer NAS), ein
  einzelnes Programm ohne Installation.
- **Ändert nichts** an deinen Dateien – es erstellt einen Bericht, du
  entscheidest.

## Was es findet

| Art | Bedeutung |
|---|---|
| **identisch** | Ordner mit gleichen Namen, gleicher Struktur und gleichem Inhalt (auch wenn der Ordner selbst anders heißt). |
| **gleicher Inhalt** | Dieselben Dateien, aber umbenannt oder anders einsortiert. |
| **ähnlich** | Zwei Versionsstände eines Ordners: zeigt, was nur in A, nur in B oder in beiden mit anderem Inhalt liegt, und ob eine Seite die andere vollständig enthält. |

Gemeldet wird immer nur die oberste Ebene: Sind `Fotos` und `Backup/Fotos`
Kopien, tauchen ihre Unterordner nicht noch einmal einzeln auf.

## So spart es Netzwerkverkehr

1. **Struktur einlesen:** Namen und Größen aller Dateien (nur Metadaten).
2. **Vorprüfung:** Eine Datei, deren Größe kein zweites Mal vorkommt, kann
   kein Duplikat sein und wird gar nicht gelesen. Bei gleicher Größe werden
   zuerst nur Anfang und Ende (je 64 KB) verglichen.
3. **Inhalt:** Nur wenn auch das übereinstimmt, wird die ganze Datei gelesen
   (SHA-256).

Alles Weitere passiert lokal auf dem Index. Ein zweiter Lauf liest nur Dateien
neu, die sich geändert haben. Bricht ein Scan ab (Strg+C), wird der bisherige
Stand gespeichert und beim nächsten Start wiederverwendet.

## Herunterladen

Unter [Releases](../../releases) die passende Datei aus dem neuesten Release
laden (jede Änderung erzeugt automatisch ein neues Release):

| System | Datei |
|---|---|
| Windows | `twintree-windows.exe` |
| Mac (Apple-Chip und Intel) | `twintree-mac.zip` |
| NAS / Linux mit ARM (z. B. UniFi UNAS) | `twintree-linux-arm64` |
| NAS / Linux mit Intel/AMD (z. B. TrueNAS SCALE) | `twintree-linux-amd64` |

Die Linux-Dateien sind nur für die NAS bzw. einen Linux-Rechner gedacht und
haben, wie dort üblich, keine Dateiendung. Auf dem Mac oder unter Windows
lassen sie sich nicht öffnen.

**Windows:** Beim ersten Start warnt SmartScreen („Der Computer wurde durch
Windows geschützt“) → *Weitere Informationen* → *Trotzdem ausführen*.

**Mac:** ZIP entpacken (Doppelklick), dann im Ordner `twintree` auf
`twintree starten.command` doppelklicken. Beim allerersten Start meldet macOS
einen nicht verifizierten Entwickler: *Systemeinstellungen → Datenschutz &
Sicherheit* → ganz unten *Dennoch öffnen* (ältere macOS-Versionen: Rechtsklick
auf die Datei → *Öffnen*). Danach startet es ohne Nachfrage. Für die
Kommandozeile liegen die Programme im Unterordner `bin`.

## Benutzung

### Bedienoberfläche (Doppelklick)

Programm starten (Mac: `twintree starten.command`). Es öffnet sich ein
Fenster mit der Adresse und der Browser mit der Bedienoberfläche. Das Fenster
bitte offen lassen, solange du arbeitest.

| Bereich | Was du dort machst |
|---|---|
| **Start** | Ordner oder Freigaben hinzufügen (eintippen oder „Durchsuchen …“), Einstellungen ändern, Scan starten und abbrechen. Ein neuer Scan liest nur, was sich geändert hat. |
| **Durchsuchen** | Alle gescannten Ordner in Spalten wie im Finder. Ein Punkt zeigt je Ordner: grün = alles darin gibt es auch anderswo, halb = teilweise, leer = nur hier. Ein Klick zeigt, wo der Inhalt sonst noch liegt (auch unter anderem Namen), in welchem Ordner er komplett steckt, womit er sich überschneidet, gleichnamige Ordner und die Dateien, die es nur dort gibt. Ordner lassen sich von hier in den Papierkorb legen oder innerhalb der Freigabe verschieben, etwa um alle Fassungen einer Sicherung in einem Sammelordner zusammenzuführen; die Herkunft steht dann in `twintree-herkunft.txt`, und ein neuer Scan ist nicht nötig. |
| **Ausmisten** | **Sicher löschbar:** Liste aller Ordner, die zusammen weg können, ohne dass irgendein Inhalt verloren geht – von mehreren gleichen Kopien bleibt immer eine. Auswählen und in den Papierkorb legen. **Hauptbestand:** Ordner, die sicher bleiben (unter „Durchsuchen“ schützen); nichts darin wird vorgeschlagen oder verschoben, die Liste behält dann bevorzugt die Kopie dort. **Fehlt im Hauptbestand:** was außerhalb liegt, aber im Hauptbestand fehlt. **Platz nach Dateityp:** wie viel je Typ doppelt ist. |
| **Kopien** | Je Gruppe auswählen, welcher Ordner bleibt. „Vorschläge übernehmen“ wählt überall den Ordner, dessen Name am wenigsten nach Kopie/Backup aussieht. |
| **Versionen** | Bei ähnlichen Ordnern: beide behalten, A oder B entfernen, Unterschiede ansehen. Hat die entfernte Seite eigene Dateien, wird davor gewarnt. |
| **Aufräumen** | Übersicht aller ausgewählten Ordner und Start des Verschiebens. |
| **Papierkorb** | Verschobene Ordner wiederherstellen oder endgültig löschen. |

Unten gibt es den Bericht als HTML- und CSV-Datei und den Knopf „Beenden“.

**So sicher ist das Aufräumen:**
- Nichts wird gelöscht. Ordner werden nur in `_twintree_Papierkorb` auf
  derselben Freigabe verschoben. Das geht sofort und lässt sich rückgängig
  machen. Endgültig gelöscht wird erst im Papierkorb, nach Rückfrage.
- Ein Ordner, der behalten werden soll (oder einen solchen enthält), wird nie
  verschoben, ebenso keiner der durchsuchten Hauptordner.
- Vor jedem Verschieben prüft twintree, ob beide Ordner noch so aussehen wie
  beim Scan (Anzahl und Größe der Dateien). Auf Wunsch wird der Inhalt
  zusätzlich komplett neu verglichen. Hat sich etwas geändert, bleibt der
  Ordner, wo er ist.

Scan, Einstellungen, Auswahl und Papierkorb-Liste liegen im Ordner `twintree`
in deinem Benutzerordner und bleiben zwischen den Starts erhalten.

Freigaben vorher verbinden:
- Windows: Pfad wie `\\truenas\daten` eintippen (oder ein Laufwerksbuchstabe)
- Mac: im Finder *Gehe zu → Mit Server verbinden* `smb://truenas/daten`,
  danach ist sie unter `/Volumes/daten` (auch über „Durchsuchen …“)

### Kommandozeile

```bash
twintree run /Volumes/daten
```

Scan und Bericht getrennt:

```bash
twintree scan -o nas.json.gz /Volumes/daten /Volumes/archiv
```

```bash
twintree report -similar 0.6 -csv liste.csv nas.json.gz
```

Wichtige Optionen (`twintree scan -h` bzw. `twintree report -h` zeigt alle):

| Option | Bedeutung |
|---|---|
| `-o DATEI` | Indexdatei (Standard `twintree-index.json.gz`); vorhandene Hashes darin werden wiederverwendet |
| `-workers N` | Dateien gleichzeitig lesen (Standard 4; über VPN eher 2) |
| `-exclude MUSTER` | Namen ignorieren, z. B. `-exclude "*.tmp"` |
| `-min-size 10MB` | kleinere Ordner im Bericht ignorieren (Standard 1 MB) |
| `-similar 0.6` | ähnliche Ordner ab 60 % Übereinstimmung zeigen (Standard 50 %) |

System- und Metadaten-Dateien (`.DS_Store`, `._*`, `Thumbs.db`,
`desktop.ini`, `@eaDir`, `#recycle`, `.zfs`, Snapshots …) werden automatisch
ignoriert. Umlaute in Dateinamen werden zwischen Mac und Windows
vereinheitlicht, Groß-/Kleinschreibung spielt keine Rolle.

### Direkt auf der NAS (SSH)

Statt alles über das Netzwerk zu lesen, kann twintree auf der NAS selbst
vergleichen. Über das Netzwerk geht dann nur das Ergebnis, bei mehreren
Terabyte nur wenige MB. Das ist der richtige Weg über VPN.

1. SSH auf der NAS einschalten (UniFi: in den Einstellungen der Konsole,
   dort auch das Passwort festlegen; Benutzer `root`).
2. In twintree unter **Start** „Direkt auf der NAS (SSH)“ wählen, Adresse und
   Passwort eingeben, **Verbinden**. Beim ersten Mal zeigt die NAS ihren
   Fingerabdruck, den du bestätigst; twintree merkt ihn sich und warnt, falls
   sich später ein anderes Gerät meldet.
3. twintree findet die Freigaben selbst (UniFi UNAS, TrueNAS, Synology) –
   anklicken, oder über „Ordner auf der NAS durchsuchen …“ wählen. Auf der
   UNAS liegen geteilte Laufwerke unter
   `/volume/<ID>/.srv/.unifi-drive/Shared_Drive/.data/<Laufwerk>`, persönliche
   unter `/volume/<ID>/.srv/.unifi-drive/<Benutzer>/.data`.
4. **Netzwerkpfad** je Ordner eintragen, z. B. `\\unas\Fotos` (Windows) oder
   `/Volumes/Fotos` (Mac). Den braucht twintree nur fürs Aufräumen: Verschoben
   wird über die Freigabe, damit Rechte und Besitzer stimmen. Ohne Netzwerkpfad
   kannst du alles ansehen und auswählen, aber nicht verschieben. Eine schon
   getroffene Auswahl bleibt erhalten, wenn du den Pfad später einträgst.
5. **Scan starten.** Fortschritt und Abbrechen wie gewohnt; ein abgebrochener
   Scan macht beim nächsten Mal auf der NAS dort weiter.

Was auf der NAS passiert: twintree legt sich im Ordner `~/.twintree` des
SSH-Benutzers ab (Programm, ca. 9 MB, und der Index). Es liest nur, ändert auf
der NAS nichts und läuft nur während des Scans. Das Passwort wird nicht
gespeichert.

Von Hand per Kommandozeile geht es auch:

```bash
scp twintree-linux-arm64 root@unas:/root/twintree
```

```bash
ssh root@unas "chmod +x /root/twintree && /root/twintree scan -workers 8 -o /root/nas.json.gz /volume/<ID>/.srv/.unifi-drive/Shared_Drive/.data/Fotos"
```

```bash
scp root@unas:/root/nas.json.gz . && twintree report nas.json.gz
```

## Geplant

- Hinweise auf den neueren Stand aus Dateiinhalten (Aufnahmedatum von Fotos,
  Änderungsdatum in Office- und PDF-Dateien)

## Entwicklung

```bash
go test ./...
```
