# SubLETool

**English** · [Русский](README.ru.md)

**Sub**title **L**anguage **E**xchange **Tool**: extracts subtitles from video files and translates them with the OpenAI API.
One executable, no installer. It opens in its own window on Windows and macOS, and in your browser on Linux.

> The interface is currently in Russian only. An English version is planned. You can translate **into any language**.

![Translating a season: the queue on the left, track selection on the right](docs/main.png)

## What it does

- Extracts subtitle tracks from MKV, MP4 and other videos with `ffmpeg`, then translates them. SRT, VTT and ASS files can be translated directly.
- Keeps names, gender and forms of address consistent: it builds a glossary for each show and reuses it in later episodes.
- Takes a whole folder: seasons and films are sorted into groups, and files that are already translated are skipped.
- Translates whole seasons at once, in parallel, with an optional requests-per-minute limit.
- Shows an estimate of cost and time before you start.
- Continues an interrupted translation from where it stopped.
- Shows the original and the translation side by side, so you can edit lines or replace a name everywhere.

The result is saved next to the source: `Movie.sub.1.eng.srt` → `Movie.sub.1.de.srt`.

![Original and translation side by side](docs/preview.png)

**Limitations:** the output is always SRT, so ASS styling is lost. Picture-based subtitles (PGS, VobSub) can't be translated, because there is no OCR.

## Install

**Windows:** download `subletool_…_windows_amd64_full.zip` from [Releases](../../releases), unpack it and run `subletool.exe`.
Everything it needs is inside, including `ffmpeg`. On an ARM computer, take `windows_arm64_full`.

If you already have `ffmpeg` in `PATH`, the much smaller archive without `_full` is enough.

**macOS 12 or later:** download `subletool_…_macos.zip`, unpack it and move `SubLETool.app` to Applications.
It runs on both Apple silicon and Intel, and `ffmpeg` is inside.

**Linux:** download the archive for your system, unpack it and run `subletool`. To work with videos, install `ffmpeg`
(`sudo apt install ffmpeg`). Subtitle files don't need it.

On first launch, enter your OpenAI API key.

The builds are not code-signed, so the system may warn you on first launch:

- **Windows:** if SmartScreen appears, choose "More info" → "Run anyway".
- **macOS:** open the app once and close the warning with "Done" (not "Move to Trash"). Then go to System Settings → Privacy & Security,
  scroll down to the message about SubLETool, click "Open Anyway" and confirm. This is needed once per downloaded version.

You can compare your download with `checksums.txt` (`checksums_macos.txt` for the Mac app) in the release, or [build it yourself](#build-from-source).

### Updates

The app tells you when a new version is out. On Windows, the "Обновить" (Update) button downloads it, checks its checksum and restarts the app.
Elsewhere it opens the release page.

### Linux

These builds are **experimental**: they are built automatically but haven't been tried by hand on real machines.
The file dialog needs `zenity` or `kdialog`.

## OpenAI key and cost

Create a key at [platform.openai.com/api-keys](https://platform.openai.com/api-keys). The API is billed separately from a ChatGPT subscription, so your API account needs credit.

With the default model, `gpt-6-luna`, the app's own estimate is roughly:

| | Subtitle lines | Cost |
|---|---|---|
| 45-minute episode | ~700 | ~$0.01 |
| Two-hour film | ~1,600 | ~$0.02 |

These figures use OpenAI prices as of 2 December 2026. Larger models can cost 20 times more or higher; the app shows an estimate before each run.

## Privacy

- Subtitle text and the title taken from the file name are sent to OpenAI. The video itself never leaves your computer.
- The key is stored as plain text in `~/.openai_key`. To avoid that, set the `OPENAI_API_KEY` environment variable instead.
- Show glossaries and settings are stored locally.
- Once a day the app asks GitHub whether there is a new release. You can turn this off in the settings.
- The app runs a local server that listens on `127.0.0.1` only and requires a random token, so other websites can't reach it.

## Command line

```
subletool                 # Windows: app window; otherwise: browser
subletool -browser        # use the browser instead of the window
subletool -no-browser     # only print the link
subletool -port 8080      # fixed port instead of a random one
subletool -version
```

On Windows, logs are written to `%LOCALAPPDATA%\SubLETool\subletool.log` when there is no console.

On macOS these options work with `SubLETool.app/Contents/MacOS/subletool`, or with the plain `darwin` archives, which have no window and no `ffmpeg`.
The app's log is `~/Library/Application Support/SubLETool/subletool.log`.

## Build from source

You need Go (see `go.mod` for the version).

```sh
.\build.ps1                             # Windows: icon + window without a console
bash scripts/build-mac-app.sh           # macOS: dist/SubLETool.app; needs Xcode command line tools, builds ffmpeg the first time
go build -o subletool ./cmd/subletool   # Linux, or a command-line program for macOS
go test ./...
```

The [changelog](CHANGELOG.md) and [roadmap](ROADMAP.md) are in Russian.

## License

[MIT](LICENSE). Licenses of bundled components are in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt).
