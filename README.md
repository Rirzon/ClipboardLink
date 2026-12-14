# ClipboardLink

Copy on one Windows PC and paste on another over your local network. A portable, open-source clipboard synchronization utility with no account or cloud service.

## Download

[Download ClipboardLink.exe](https://github.com/Rirzon/ClipboardLink/releases/latest/download/ClipboardLink.exe)

[All releases](https://github.com/Rirzon/ClipboardLink/releases)

## Features

- Automatic bidirectional synchronization of text, links and compatible bitmap images
- Copy and paste files and folders, including nested and empty folders
- On-demand file transfers without an automatic Downloads folder or received-file cache
- Local device discovery and optional manual IPv4 addresses
- TLS 1.3 with mutual authentication using a shared random pairing code
- Dark interface, system tray controls and optional Windows startup
- Single-instance protection and automatic rediscovery after network interruptions
- No installation, administrator privileges for normal operation, or permanent clipboard history

## Requirements

- Windows 10 or 11 (x64)
- Computers on the same private IPv4 subnet
- The same ClipboardLink version running on each computer
- TCP 43129 and UDP 43130 allowed on the private network if required

## Usage

1. Run `ClipboardLink.exe` on each computer.
2. Select **New code** on one computer, then **Copy code**. Share the code privately and enter it on the other computers.
3. Select **Apply** on each computer and wait for **Connected**.
4. Copy an item on one computer and paste it on another.

Close the window to keep syncing in the system tray. Use **Pause syncing** or **Exit** to stop synchronization. Enable **Start with Windows** if desired. Keep the executable in a fixed location. If its location changes, disable and re-enable startup to refresh the path.

If automatic discovery fails, enter the other computer's private IPv4 address and select **Apply**. Allow the app through Windows Firewall on private networks only if prompted. Do not disable your firewall or forward the ports on your router. After reconnecting, copy a new item; previous clipboard content is not automatically resent.

## Files and folders

ClipboardLink shares file and folder metadata when copied in File Explorer. A compatible destination requests the file contents through Windows virtual clipboard formats (`FileGroupDescriptorW` and `FileContents`). Files are written by the destination application, not downloaded automatically by ClipboardLink. Some applications may request contents before an explicit paste.

Keep both computers online and ClipboardLink running. Do not replace the source clipboard or modify the source files until the transfer finishes. Copying another item, pausing or exiting invalidates the previous offer. Interrupted pastes may leave incomplete files at the destination. Transfer progress in the sending app reflects the latest read position, not confirmation of a completed paste.

There is no fixed file-size limit. Disk space, filesystem limits, network stability and application compatibility still apply. Text is limited to 32 MiB, bitmap images to 128 MiB, and file selections to 4,096 entries (including directories), 1 MiB of metadata and 259 UTF-16 code units per relative path. Symbolic links, junctions, reparse points and remote file placeholders are not supported. Unsupported or unreadable selections are rejected. Some applications do not accept virtual clipboard files.

## Security and privacy

ClipboardLink is intended for trusted devices on a private network. Clipboard traffic is encrypted with TLS 1.3 and authenticated using a randomly generated shared pairing code. The code is protected locally using Windows DPAPI. Anyone who knows the code and is on the permitted local subnet can join the group. Generate a new code and apply it to the remaining devices to revoke access.

Active synchronization can share sensitive clipboard content with all paired devices. Pause before copying passwords or other secrets. The Copy code button keeps the pairing code local, and the app filters standalone valid pairing codes and text containing the current or pending code. It is not a general secret detector. Windows and other applications may retain their own clipboard history.

The project has not undergone an independent security audit. The executable is not digitally signed. Compatibility and performance may vary across devices and applications.

## Build from source

Go 1.23.2 or later is required for development. End users do not need Go. The embedded Windows icon resource is included.

```powershell
.\build.ps1
```

Run tests with `go test ./...`. Windows-specific clipboard and structure tests require Windows.

## License

[MIT](LICENSE)
