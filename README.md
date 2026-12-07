# LiftLefty

**A tiny click fix for the Logitech Lift Left and a Windows laptop touchpad.**

Windows has one primary mouse button setting for the whole desktop. Changing it for a left-handed Lift also changes the laptop touchpad. LiftLefty watches which device you move and switches that setting automatically: the Lift gets its preferred button order, while the touchpad returns to the normal order.

It is a small, standalone Go program. It needs no driver, Logitech Options+, account, administrator access, or background service.

## Compatibility

- Tested on Windows 11 x64 with a **Logitech Lift Left connected over Bluetooth** (`B031`) and a laptop precision touchpad.
- The Logi Bolt receiver and other Lift models have different device IDs and are not detected by this build.
- Only one copy runs at a time.

## Run

Download `LiftLefty.exe` from [Releases](https://github.com/dcollaoa/LiftLefty/releases) and run it in your Windows user session. Keep Windows **Settings → Bluetooth & devices → Mouse → Primary mouse button** set to **Left**. The program runs quietly in the background.

To start it with Windows, press `Win + R`, enter `shell:startup`, and place a shortcut to `LiftLefty.exe` in that folder.

To stop it and restore the normal button order, run:

```powershell
.\LiftLefty.exe --stop
```

If the program is already closed and the buttons still seem swapped, run `LiftLefty.exe --reset`.

## Build from source

Requires Go 1.27 or newer. On Windows, from this repository:

```powershell
go build -ldflags "-H windowsgui" -o LiftLefty.exe .
```

From Linux or WSL:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -ldflags="-H windowsgui" -o LiftLefty.exe .
```

The program uses the Go standard library and Windows APIs; there are no external Go dependencies.

## How it works

Windows Raw Input identifies activity from the Lift's Bluetooth device. A cursor position watcher also catches movement from precision touchpads that do not send ordinary mouse Raw Input. The program calls `SwapMouseButton` for the active device and restores the normal order when it exits.

**Move the pointer with the device you are about to click.** Because Windows has a global button setting, a click immediately after switching devices without moving the pointer may still use the previous device's order. Other mice and touchpads use the normal order.

## License

MIT. See [LICENSE](LICENSE).
