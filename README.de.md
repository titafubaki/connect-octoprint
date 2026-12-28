# OctoPrint printers for Prusa Connect

OctoPrint-Drucker in Prusa Connect Local. [English](README.md)

Eine Erweiterung für das selbst gehostete Prusa Connect (ab `v0.1.0-beta.4`).
Damit erscheint ein Drucker, der an einem OctoPrint hängt, zum Beispiel ein
Ender 3, in der Druckerliste neben den Prusa-Druckern.

In OctoPrint selbst muss nichts installiert werden. Hinzugefügt wird der Drucker
über den normalen Knopf **Add printer**.

## Was geht

- OctoPrints im Heimnetz finden und über **Add printer** hinzufügen, ohne einen
  Schlüssel abzutippen
- Zustand, Düsen- und Betttemperatur, Fortschritt und Restzeit
- Drucken, pausieren, fortsetzen, abbrechen
- Düse und Bett aufheizen (höchstens 300 °C und 120 °C)
- Achsen bewegen, Home fahren, Filament vor- und zurückschieben, Motoren
  abschalten
- Eigenen G-Code senden
- Kamerabild aus OctoPrint, beim Hinzufügen von selbst eingerichtet
- OctoPrint verbindet sich von selbst, sobald du den Drucker einschaltest
- G-Code hochladen, Dateien und Ordner ansehen, anlegen und löschen
- Dateien auf der SD-Karte im Drucker ansehen, drucken und löschen
- Druckverlauf in Prusa Connect
- Mehrere OctoPrints, jedes mit eigener Freigabe

## Was nicht geht

- **Antworten auf G-Code:** Was der Drucker antwortet, etwa auf `M115`, steht nur
  im Terminal von OctoPrint. OctoPrint gibt es nicht weiter.
- **Auf die SD-Karte hochladen:** Über das USB-Kabel dauert das viele Minuten.
  Hochgeladenes landet deshalb immer im Speicher von OctoPrint (`local`). Ordner
  auf der Karte lassen sich weder anlegen noch löschen.
- **Lange Dateinamen auf der Karte:** Oft liefert der Drucker nur Kurznamen wie
  `LONG_C~1.GCO`.
- **Vorschaubilder** der Dateien und die **Druckraumgröße** auf der Druckerseite.
- **Drucken, solange der Drucker offline ist:** Prusa Connect sperrt dann den
  Knopf „Print“. Hochladen geht trotzdem.
- Am Drucker steht dauerhaft der blaue Hinweis „No capability profile covered
  this model and firmware“. Er kommt vom Server und ist harmlos. Erweiterungen
  können solche Profile derzeit nicht mitliefern.

## Installieren

In Prusa Connect **Settings → Extensions** öffnen, **OctoPrint printers for Prusa
Connect** suchen und auf **Install** klicken. Die Erweiterung läuft auf dem Rechner,
auf dem **Prusa Connect** läuft, nicht auf dem Pi mit OctoPrint. Es gibt Programme
für Linux (64-Bit-PC, Raspberry Pi mit 64 Bit und mit 32 Bit ab dem Pi 2), macOS und
Windows.

Die Erweiterung fragt nach einem eigenen Datenordner. Darin liegen die Schlüssel, die
deine OctoPrints ihr geben.

Läuft Prusa Connect in Docker, findet es OctoPrint nur mit
`network_mode: host`. Ohne diese Einstellung trägst du den Drucker
[von Hand](#von-hand-eintragen) ein.

## Drucker hinzufügen

Prusa Connect ist noch nicht ganz übersetzt. Die Texte der Erweiterung sind deutsch,
Knöpfe wie **Approve** gehören zu Prusa Connect und bleiben vorerst englisch.

1. In Prusa Connect **Printers** öffnen und auf **Add printer** klicken. Die Datei
   für den USB-Stick ist nur für Prusa-Drucker, die brauchst du nicht.
2. Nach einigen Sekunden erscheint dein OctoPrint von selbst mit seiner Adresse.
   Stimmt die Adresse, auf **Approve** klicken. Den Code musst du nicht
   vergleichen, OctoPrint zeigt keinen an.
3. Ein Fenster erklärt den zweiten Schritt: Auf **OctoPrint öffnen** klicken, dich
   dort anmelden und die Zugriffsanfrage von „Prusa Connect“ mit **Erlauben**
   (*Allow*) beantworten. Dafür sind zehn Minuten Zeit.

Das Fenster schließt sich dann von selbst, und im Assistenten steht „Printer
connected“. Hat OctoPrint eine Kamera, die ein Bild liefert, ist sie auch gleich da.

Gut zu wissen:

- Den Assistenten immer über die Seite **Printers** öffnen. Wer seine Adresse
  direkt aufruft oder ihn von der Startseite aus öffnet, bekommt kein OctoPrint
  angezeigt.
- Lässt dein Server neue Drucker ohne Nachfrage zu, erscheint statt des Codes
  unten rechts „OctoPrint … gefunden“ mit dem Knopf **Hinzufügen**.
- Hat dein OctoPrint keinen Namen, heißt es im Assistenten nur „OctoPrint“. Den
  Namen gibst du in OctoPrint unter *Einstellungen → Aussehen* ein. Steht
  dort oder im Druckerprofil „Ender 3 V2“, erkennt die Erweiterung auch das Modell.
- Gib dem Pi im Router eine feste IP-Adresse. Ändert sie sich, verliert Prusa
  Connect die Verbindung.

### Von Hand eintragen

Nötig, wenn die Suche nichts findet. Sie reicht nur bis zum Rand des eigenen
Netzes, also nicht in Gastnetze, durch ein VPN oder aus Docker ohne
`network_mode: host` heraus.

1. *Settings → Extensions → OctoPrint printers for Prusa Connect* öffnen,
   Reiter **OctoPrint printers**.
2. Name, Adresse und Modell eingeben und auf **Hinzufügen** klicken.
3. In OctoPrint auf **Erlauben** klicken, wie es das Fenster zeigt.

Nach wenigen Sekunden steht dort „Verbunden“.

## Drucker ein- und ausschalten

Der Pi läuft oft durch, während der Drucker aus ist. Schaltest du den Drucker ein,
sagt die Erweiterung OctoPrint nach ein paar Sekunden, dass es sich verbinden soll.
Nach etwa zehn Sekunden steht der Drucker auf „Idle“.

Woran sie das Einschalten erkennt: Der USB-Anschluss des Druckers taucht am Pi auf.
Manche Drucker bekommen über das USB-Kabel Strom vom Pi, dann leuchtet oft auch das
Display weiter. Bei denen ist der Anschluss immer da, und das Einschalten fällt
nicht auf. Dann hilft eines davon:

- Die Seite des Druckers in Prusa Connect öffnen. Hat OctoPrint den Drucker
  verloren, versucht es alle 30 Sekunden, ihn zu erreichen, solange sie offen ist.
- Dort auf **Verbinden** klicken, wenn der Knopf erscheint.

Wer in OctoPrint selbst auf *Trennen* klickt, bleibt getrennt, bis der Drucker aus-
und eingeschaltet wird oder jemand auf **Verbinden** klickt.

Manche Drucker starten neu, wenn OctoPrint sich verbindet. Wer oft direkt am Drucker
von der SD-Karte druckt und das nicht will, schaltet die Automatik im Reiter
**Settings** der Erweiterung aus.

### Kamera

Beim Hinzufügen übernimmt die Erweiterung die Kamera aus den Webcam-Einstellungen
von OctoPrint, sofern sie ein Bild liefert. Es steht auf der Druckerseite unter
**Cameras**. Kommt die Kamera erst später dazu, im Reiter **OctoPrint printers** auf
**Kamera hinzufügen** klicken.

Prusa Connect holt das Bild selbst. Die Adressen müssen also von dem Rechner
erreichbar sein, auf dem es läuft. Bleibt das Bild schwarz, die Kamera dort
entfernen und von Hand mit der richtigen Adresse anlegen, bei OctoPi meist
`http://<Pi>/webcam/?action=stream` und `http://<Pi>/webcam/?action=snapshot`.
Adressen mit einem Passwort darin übernimmt die Erweiterung nicht, weil jeder mit
Zugriff auf den Drucker sie lesen könnte.

### Achsen und G-Code

Die Pfeiltasten sind auf der Druckerseite unter **Controls**, die Konsole für
G-Code darunter bei **Advanced**.

Läuft Prusa Connect mit Anmeldung, darf anfangs niemand G-Code senden, auch der
Administrator nicht. Als Administrator im Reiter **OctoPrint printers** auf
**G-Code erlauben** und dann auf **Für mich erlauben** klicken. Das gilt nur für dich
und diesen Drucker, **G-Code sperren** nimmt es zurück. Ohne Anmeldung gibt es den Knopf nicht, dort
geht es sofort.

### SD-Karte

Auf der Druckerseite unter **Files** links oben von `local` auf `sdcard`
umschalten. Die Auswahl erscheint nur, solange OctoPrint eine Karte erkennt.

## Wenn OctoPrint nicht gefunden wird

- Bist du über die Seite **Printers** in den Assistenten gegangen?
- Ist der Pi an, und hängt er im selben Netz wie Prusa Connect?
- Läuft Prusa Connect in Docker? Dann braucht es `network_mode: host`.
- Sind in OctoPrint die mitgelieferten Plugins *Discovery* und *Application Keys*
  eingeschaltet? Ohne sie kann es weder gefunden werden noch einen Schlüssel geben.
- Steht der Drucker schon in der Liste? Dann wird er nicht noch einmal angeboten.

Hilft das nicht, den Drucker [von Hand](#von-hand-eintragen) eintragen.

## Wenn es nicht verbindet

Der Grund steht im Reiter **Log** der Erweiterung.

| Meldung | Bedeutung |
| --- | --- |
| `no access` | OctoPrint hat den Zugriff nicht erlaubt, oder er wurde dort gelöscht. Auf **Bei OctoPrint anfragen** klicken. |
| `connection refused`, `no route to host`, Zeitüberschreitung | Adresse falsch oder der Pi ist aus |
| `no such host` | Der Server kann den Namen nicht auflösen. Nimm die IP-Adresse, vor allem bei Docker und bei Namen auf `.local`. |

Steht der Drucker auf „Offline“, sagt die Zeile über den Reitern der Druckerseite,
woran es liegt: Der Drucker ist aus, oder OctoPrint ist nicht mit ihm verbunden.
Siehe [Drucker ein- und ausschalten](#drucker-ein--und-ausschalten).

Wird eine Bewegung als zu weit abgelehnt, stimmt meist die Druckraumgröße im
Druckerprofil von OctoPrint nicht. Keine Bewegung darf länger sein als die Achse.

## Womit sie sich verbindet

- **Mit den OctoPrints, die du hinzufügst**, unter der Adresse, die du eingegeben oder
  bestätigt hast. Sie bekommen ihren API-Schlüssel, deine Befehle und die Dateien, die
  du druckst.
- **Mit deinem Heimnetz**, nur während du einen Drucker hinzufügst. Sie fragt per
  Multicast DNS (`224.0.0.251`, Port 5353), welche OctoPrints da sind, und prüft die,
  die antworten.

Sonst verbindet sie sich mit nichts und schickt nichts ins Internet, außer die Adresse
deines OctoPrint liegt dort.

## Sicherheit

- Die Schlüssel, die OctoPrint nach dem **Erlauben** gibt, liegen im Datenordner der
  Erweiterung in einer Datei, die nur das Benutzerkonto des Servers lesen darf.
  Angezeigt wird keiner davon. Bei einer `http://`-Adresse geht der Schlüssel
  unverschlüsselt durch dein Netz.
- **Vor „Approve“ auf die Adresse schauen.** Im Heimnetz kann sich jedes Gerät als
  OctoPrint ausgeben.
- Wer in Prusa Connect den Drucker bedienen darf, darf damit auch auf dem
  OctoPrint drucken, Dateien löschen und die Achsen bewegen.
- **Vor dem Bewegen Home fahren.** Vorher weiß der Drucker nicht, wo er steht, und
  kann gegen den Rahmen oder ins Bett fahren.
- G-Code wird kaum geprüft. Gesperrt sind nur `M28`, `M29`, `M30`, `M997` und
  D-Codes, also Dateien auf der Karte ändern, Firmware überspielen und in den
  Speicher schreiben.

## Entfernen

Einen Drucker im Reiter **OctoPrint printers** mit **Entfernen**. Er bleibt mit
seinem Verlauf in der Druckerliste, bis du ihn dort stilllegst. Dabei startet die
Erweiterung kurz neu. Laufende Drucke auf anderen OctoPrints laufen weiter.

Den Schlüssel vergisst die Erweiterung dabei. In OctoPrint steht er weiter unter
*Application Keys*, bis du ihn dort löschst.

Die ganze Erweiterung entfernst du auf ihrer Seite mit **Remove**. Ihr Datenordner
bleibt dabei auf dem Server liegen.

## Selbst bauen

Nötig sind Go 1.27 und curl. `sh build.sh` holt das SDK von Prusa, testet und baut
`release/` und dasselbe als gepacktes Paket. Zum Installieren Prusa Connect anhalten, im
Ordner von Prusa Connect diesen Befehl ausführen und es wieder starten:

```bash
./prusa-connect module add github.com/titafubaki/connect-octoprint@0.5.0 -from /pfad/zu/connect-octoprint-0.5.0.tar.gz -approve
```

| Ordner | Inhalt |
| --- | --- |
| `driver/` | die Übersetzung zwischen Prusa Connect und der REST-API von OctoPrint, die Suche im Netz, die Schlüssel und das Verbinden nach dem Einschalten |
| `ui/` | die Seite „OctoPrint printers“, der Teil im Assistenten und die Zeile auf der Druckerseite. Die Texte liegen in `ui/locales/`. |
| `openapi.json` | die Aufrufe, mit denen die Seite sucht, Schlüssel anfragt und OctoPrint verbindet |
| `module.yaml` | die Beschreibung, die der Server bei der Installation liest |

Die Tests gegen ein echtes OctoPrint laufen nur mit `OCTOPRINT_URL` und
`OCTOPRINT_KEY`. **Sie heizen, bewegen die Achsen und drucken**, also nur mit dem virtuellen Drucker
von OctoPrint benutzen.

## Lizenz

Baut auf dem SDK von [Prusa Connect](https://github.com/prusa3d/prusa-connect)
von Prusa Research a.s. auf und steht deshalb unter derselben Lizenz, siehe
`LICENSE`. Sie ist kostenlos.
Dies ist kein Produkt von Prusa Research oder OctoPrint.
[OctoPrint is a registered trademark](https://octoprint.org) von Gina Häußge.
