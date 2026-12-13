# TurboDM Universal

Modern, ultra-fast cross-platform download manager (**Go Core + Embedded Sweet Web UI + Native Android APK**).

Supports **Linux, Debian/Ubuntu, Arch Linux, macOS, FreeBSD, OpenBSD, NetBSD, DragonFly BSD, illumos/Solaris (Unix), and Android** from a single clean codebase with zero external Go dependencies.

## Features / Özellikler

- **Multi-Segment Dynamic Acceleration (1–32 Connections)**: Automatic range probing, dynamic idle-worker splitting, live connection scaling, and pause/resume persistence (`.tdm.meta`).
- **HLS (`.m3u8`) & AES-128-CBC Decrypt**: Full Master/Media playlist parsing, `#EXT-X-MAP` initialization segments, and encrypted segment decryption.
- **Video Site Support (`yt-dlp` / `ffmpeg`)**: Format discovery and adaptive stream merging when `yt-dlp` is installed on desktop platforms.
- **Batch URL Expansion & Site Grabber**: Numeric/alphabetic pattern ranges (`[01-25]`, `[1-9:2]`, `[a-f]`) and HTML link crawler with category filtering.
- **Sweet Embedded Web UI (`//go:embed`)**: Midnight Twilight (Dark) & Soft Cloud (Light) themes, live SVG speed sparkline, per-segment progress visualization, and instant TR / EN toggle.
- **Browser Extension Companion**: Built-in API server (`127.0.0.1:19283`) compatible with the included Chrome/Edge/Firefox `BrowserExtension`.
- **Android Native App**: Background `ForegroundService` + native Go JNI library (`arm64-v8a`, `armeabi-v7a`, `x86_64`) + WebView UI + Share Intent capture.

## Platform Packages

Download prebuilt binaries and installers directly from the [GitHub Releases](https://github.com/said19605353gemini-cell/TurboDM-Universal/releases) page:

| Platform | Artifact | Install / Run |
| --- | --- | --- |
| **Debian / Ubuntu** | `turbodm_*_amd64.deb`, `*_arm64.deb` | `sudo apt install ./turbodm_*.deb` |
| **Arch Linux** | `turbodm-*.pkg.tar.zst`, `PKGBUILD` | `sudo pacman -U turbodm-*.pkg.tar.zst` |
| **Linux Generic** | `TurboDM-*-linux-{amd64,arm64}.tar.gz` | Extract & run `sudo ./install.sh` |
| **Linux AppImage** | `TurboDM-*-x86_64.AppImage` | `chmod +x *.AppImage && ./TurboDM-*.AppImage` |
| **macOS** | `TurboDM-*-macos-{arm64,amd64}.dmg` | Open `.dmg` & drag `TurboDM.app` to Applications |
| **FreeBSD** | `TurboDM-*-freebsd-{amd64,arm64}.tar.gz` | Extract, `install.sh` (optional `turbodm.rc`) |
| **OpenBSD / NetBSD / DragonFly** | `TurboDM-*-{openbsd,netbsd,dragonfly}-amd64.tar.gz` | Extract & run `./turbodm` |
| **Unix (illumos / Solaris / POSIX)** | `TurboDM-*-{illumos,solaris}-amd64.tar.gz`, `unix-posix-src.tar.gz` | `make && sudo make install` |
| **Android** | `TurboDM-*-android-universal.apk` | Install APK (`arm64-v8a`, `armeabi-v7a`, `x86_64`) |

## Building from Source (Any POSIX / Unix / Linux / BSD / macOS)

Requires **Go 1.23+**:

```sh
git clone https://github.com/said19605353gemini-cell/TurboDM-Universal.git
cd TurboDM-Universal
make build
./turbodm
```

CLI single-file download mode:

```sh
./turbodm download https://example.com/archive.zip -c 16 -o archive.zip
```

Headless server mode:

```sh
./turbodm --headless --host 0.0.0.0 --port 19283
```

## License

MIT — see [LICENSE](LICENSE).
