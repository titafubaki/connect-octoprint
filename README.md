# OctoPrint printers for Prusa Connect

An extension for the self-hosted Prusa Connect (`v0.1.0-beta.4` or newer). A
printer that runs on OctoPrint, such as an Ender-3, appears in the printers list
next to your Prusa printers.

Nothing has to be installed in OctoPrint. You add the printer with the usual
**Add printer** button.

[Deutsche Anleitung](https://github.com/titafubaki/connect-octoprint/blob/main/README.de.md)

## What works

- Finding OctoPrints on your local network and adding them through **Add
  printer**, without copying an API key
- State, nozzle and bed temperature, progress and time left
- Starting, pausing, resuming and cancelling prints
- Heating the nozzle and the bed (up to 300 °C and 120 °C)
- Moving the axes, homing, extruding and retracting, switching the motors off
- Sending your own G-code
- The camera of OctoPrint, set up while you add the printer
- OctoPrint connects by itself when you switch the printer on
- Uploading G-code, and browsing, creating and deleting files and folders
- Browsing, printing and deleting files on the SD card in the printer
- Print history in Prusa Connect
- Several OctoPrints, each with its own access

## What does not work

- **Answers to G-code.** What the printer answers, to `M115` for example, is only
  in the terminal of OctoPrint. OctoPrint does not pass it on.
- **Uploading to the SD card.** It takes many minutes over the USB cable, so an
  upload always goes to the storage of OctoPrint (`local`). Folders on the card
  cannot be created or deleted.
- **Long file names on the card.** Printers often report short names only, such as
  `LONG_C~1.GCO`.
- **Thumbnails** of files, and the **build volume** on the printer page.
- **Printing while the printer is offline.** Prusa Connect locks its Print button
  then. Uploading still works.
- The printer page always shows the blue note "No capability profile covered this
  model and firmware". It comes from the server and is harmless. Extensions cannot
  bring such profiles yet.

## Install

In Prusa Connect open **Settings → Extensions**, find **OctoPrint printers for
Prusa Connect** and click **Install**. It runs on the machine Prusa Connect runs
on, not on the Pi with OctoPrint. There are programs for Linux (64-bit PC,
64-bit and 32-bit Raspberry Pi from the Pi 2 on), macOS and Windows.

The extension asks for a data directory of its own. It keeps the keys there that
your OctoPrints give it.

If Prusa Connect runs in Docker, it finds OctoPrints only with
`network_mode: host`. Without it, add the printer [by hand](#add-a-printer-by-hand).

## Add a printer

1. Open **Printers** in Prusa Connect and click **Add printer**. The file for the
   USB drive is for Prusa printers only, you do not need it.
2. After a few seconds your OctoPrint appears with its address. If the address is
   right, click **Approve**. There is no code to compare, OctoPrint does not show
   one.
3. A window explains the second step: click **Open OctoPrint**, sign in there and
   answer the access request of "Prusa Connect" with **Allow**. You have ten
   minutes.

The window then closes by itself, and the wizard says "Printer connected". If
OctoPrint has a camera that gives a picture, it is there too.

Good to know:

- Always open the wizard from the **Printers** page. It shows no OctoPrint when you
  open its address directly or from the home page.
- If your server admits new printers without asking, you see "Found the
  OctoPrint …" with an **Add** button at the bottom right instead of the code.
- An OctoPrint without a name is just "OctoPrint" in the wizard. You set the name in
  OctoPrint under *Settings → Appearance*. If the name or the printer profile says
  "Ender 3 V2", the extension also recognises the model.
- Give the Pi a fixed IP address in your router. If the address changes, Prusa
  Connect loses the connection.

### Add a printer by hand

You need this when the search finds nothing. The search ends where your own network
ends, so it does not reach guest networks, through a VPN, or out of Docker without
`network_mode: host`.

1. Open *Settings → Extensions → OctoPrint printers for Prusa Connect*, tab
   **OctoPrint printers**.
2. Enter name, address and model, and click **Add**.
3. Click **Allow** in OctoPrint, as the window shows.

After a few seconds it says "Connected".

## Switch the printer on and off

The Pi often keeps running while the printer is off. When you switch the printer
on, the extension tells OctoPrint after a few seconds to connect. After about ten
seconds the printer is "Idle".

It notices the switch because the USB port of the printer appears on the Pi. Some
printers draw power from the Pi over the USB cable, and their display often stays
lit. Their port is always there, so nobody can see that they were switched on. One
of these helps:

- Open the page of the printer in Prusa Connect. If OctoPrint lost the printer, it
  is tried every 30 seconds while that page is open.
- Click **Connect** there when the button appears.

If you click *Disconnect* in OctoPrint itself, it stays disconnected until the
printer is switched off and on or somebody clicks **Connect**.

Some printers restart when OctoPrint connects. If you often print from the SD card
at the printer itself and do not want that, switch the automatic connection off on
the **Settings** tab of the extension.

### Camera

While you add a printer, the extension takes the camera from the webcam settings of
OctoPrint, if it gives a picture. It is on the printer page under **Cameras**. If you
connect a camera later, click **Add camera** on the **OctoPrint printers** tab.

Prusa Connect fetches the picture itself, so the machine it runs on has to reach the
addresses. If the picture stays black, remove the camera there and add it by hand
with the right addresses. On OctoPi these are usually
`http://<Pi>/webcam/?action=stream` and `http://<Pi>/webcam/?action=snapshot`. The
extension does not take an address with a password in it, because everybody with
access to the printer could read it.

### Axes and G-code

The arrow keys are on the printer page under **Controls**, the G-code console below
them under **Advanced**.

If Prusa Connect has sign-in on, nobody may send G-code at first, not even the
administrator. As an administrator, click **Allow G-code** on the **OctoPrint
printers** tab and then **Allow it for me**. This counts for you and this printer
only, and **Stop G-code** takes it back. Without sign-in there is no such button and it
works at once.

### SD card

On the printer page under **Files**, switch from `local` to `sdcard` at the top left.
The choice is only there while OctoPrint sees a card.

## When OctoPrint is not found

- Did you open the wizard from the **Printers** page?
- Is the Pi on, and is it in the same network as Prusa Connect?
- Does Prusa Connect run in Docker? Then it needs `network_mode: host`.
- Are the plugins *Discovery* and *Application Keys*, which come with OctoPrint,
  switched on? Without them it cannot be found and cannot give a key.
- Is the printer already in the list? Then it is not offered again.

If none of this helps, add the printer [by hand](#add-a-printer-by-hand).

## When it does not connect

The reason is on the **Log** tab of the extension.

| Message | Meaning |
| --- | --- |
| `no access` | OctoPrint has not allowed the access, or it was deleted there. Click **Ask OctoPrint for access**. |
| `connection refused`, `no route to host`, a timeout | The address is wrong or the Pi is off |
| `no such host` | The server cannot resolve the name. Use the IP address, above all with Docker and with names ending in `.local`. |

If the printer is "Offline", the line above the tabs of the printer page says why:
the printer is off, or OctoPrint is not connected to it. See
[Switch the printer on and off](#switch-the-printer-on-and-off).

If a move is refused as too far, the build volume in the printer profile of OctoPrint
is usually wrong. No move may be longer than the axis.

## What it connects to

- **The OctoPrints you add**, at the address you gave or approved. It sends them their
  API key, your commands and the files you print.
- **Your local network**, only while you add a printer. It asks which OctoPrints are
  there with multicast DNS (`224.0.0.251`, port 5353), and checks the ones that answer.

It connects to nothing else and sends nothing to the internet, unless the address of
your OctoPrint is there.

## Safety

- The keys that OctoPrint gives after **Allow** are in one file in the data directory
  of the extension, which only the account of the server may read. No key is ever
  shown. With an `http://` address the key travels through your network unencrypted.
- **Look at the address before you click Approve.** Every device on your network can
  claim to be an OctoPrint.
- Everybody who may control the printer in Prusa Connect can also print, delete files
  and move the axes on that OctoPrint.
- **Home before you move.** Until then the printer does not know where it is and can
  hit the frame or the bed.
- G-code is hardly checked. Only `M28`, `M29`, `M30`, `M997` and D-codes are blocked,
  which change files on the card, flash the firmware and write to the memory.

## Remove

Remove a printer with **Remove** on the **OctoPrint printers** tab. It stays in the
printers list with its history until you retire it there. The extension restarts
briefly. Prints on other OctoPrints go on.

The extension forgets the key. In OctoPrint it stays under *Application Keys* until
you delete it there.

Remove the whole extension with **Remove** on its page. Its data directory stays on
the server.

## Build it yourself

You need Go 1.27 and curl. `sh build.sh` fetches the SDK from Prusa, runs the tests and
builds `release/` and the same as an archive. To install that build, stop Prusa Connect,
run this in its directory and start it again:

```bash
./prusa-connect module add github.com/titafubaki/connect-octoprint@0.5.0 -from /path/to/connect-octoprint-0.5.0.tar.gz -approve
```

| Path | What it is |
| --- | --- |
| `driver/` | the translation between Prusa Connect and the REST API of OctoPrint, the search on the network, the keys, and connecting after the printer is switched on |
| `ui/` | the "OctoPrint printers" tab, the part in the wizard and the line on the printer page. It is plain JavaScript and ships as it is, without a build. The texts are in `ui/locales/`. |
| `openapi.json` | the calls the page makes to search, to ask for a key and to connect |
| `module.yaml` | the manifest the server reads at install |

The tests against a real OctoPrint only run with `OCTOPRINT_URL` and `OCTOPRINT_KEY`.
**They heat, move the axes and print**, so use them with the virtual printer of
OctoPrint only.

Questions and problems: [Issues](https://github.com/titafubaki/connect-octoprint/issues)

## Licence

Free to use. It builds on the SDK of [Prusa Connect](https://github.com/prusa3d/prusa-connect)
by Prusa Research a.s. and is therefore under the same licence, see `LICENSE`.

This is not a product of Prusa Research or of OctoPrint.
[OctoPrint is a registered trademark](https://octoprint.org) of Gina Häußge.
