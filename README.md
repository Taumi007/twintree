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
| Windows | `twintree-windows-amd64.exe` |
| Mac mit Apple-Chip (M1–M4) | `twintree-darwin-arm64` |
| Mac mit Intel | `twintree-darwin-amd64` |
| NAS / Linux (ARM, z. B. UniFi UNAS) | `twintree-linux-arm64` |
| Linux (Intel/AMD, z. B. TrueNAS SCALE) | `twintree-linux-amd64` |

**Windows:** Beim ersten Start warnt SmartScreen („Der Computer wurde durch
Windows geschützt“) → *Weitere Informationen* → *Trotzdem ausführen*.

**Mac:** Im Terminal einmal ausführbar machen und die Download-Sperre entfernen:

```bash
chmod +x twintree-darwin-arm64
```

```bash
xattr -d com.apple.quarantine twintree-darwin-arm64
```

## Benutzung

### Einfach: Doppelklick

Programm starten, die Ordner ins Fenster ziehen (oder den Pfad eintippen),
leere Zeile = los. Am Ende öffnet sich der Bericht im Browser. Index, Bericht
und eine CSV-Liste liegen im Ordner `twintree` in deinem Benutzerordner.

Freigaben vorher verbinden:
- Windows: Pfad wie `\\truenas\daten` (oder ein Laufwerksbuchstabe)
- Mac: im Finder *Gehe zu → Mit Server verbinden* `smb://truenas/daten`,
  danach ist sie unter `/Volumes/daten`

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

### Direkt auf der NAS (per SSH)

Statt alles übers Netzwerk zu lesen, kann das Programm auf der NAS selbst
laufen; zurück kommt nur die Indexdatei (wenige MB). Beispiel TrueNAS SCALE
(Intel/AMD):

```bash
scp twintree-linux-amd64 admin@truenas:/tmp/twintree
```

```bash
ssh admin@truenas "chmod +x /tmp/twintree && /tmp/twintree scan -workers 8 -o /tmp/nas.json.gz /mnt/pool/daten"
```

```bash
scp admin@truenas:/tmp/nas.json.gz . && twintree report nas.json.gz
```

Die Pfade im Bericht sind dann die der NAS. Eine bequemere, automatische
Variante ist geplant.

## Geplant

- Weboberfläche zum Auswählen, welche Kopie bleibt, mit Verschieben der
  übrigen in einen Papierkorb-Ordner (rückgängig machbar, mit erneuter
  Prüfung vor dem Verschieben)
- Hinweise auf den neueren Stand aus Dateiinhalten (Aufnahmedatum von Fotos,
  Änderungsdatum in Office- und PDF-Dateien)
- SSH-Modus, der das Programm selbst auf die NAS kopiert und startet

## Entwicklung

```bash
go test ./...
```
