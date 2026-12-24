# CLAUDE.md

Guidance for Claude Code when working in this repository.

## What this is

SubLETool (**Sub**title **L**anguage **E**xchange **Tool**; formerly SubTool — the local folder is still `subtool`) — a single Go binary with an embedded web UI that extracts subtitles from video files (ffprobe/ffmpeg)
and translates them via the OpenAI API. Runs on Windows, macOS, Linux. Plan: `ROADMAP.md`.
History: `CHANGELOG.md` — add an entry under `[Unreleased]` for every user-visible change.

## Layout

```
cmd/subletool/          entry point: flags, server, UI mode; //go:generate for the Windows icon
  window_windows.go   native window via jchv/go-webview2 (pure Go, no CGO), console attach, message box
  window_darwin.go    native window: AppKit + WKWebView via purego (no CGO), menu, dialogs, file panel
  window_other.go     stubs: no window on Linux yet → browser mode
internal/subs/        SRT/VTT/ASS parsing, validation, output file naming (pure, well tested)
internal/translate/   OpenAI client, rate limiter, batching/retry/split, resume (.progress.json)
internal/media/       ffprobe/ffmpeg: list and extract subtitle streams
internal/server/      HTTP server, security guard, SSE job runner, handlers
internal/platform/    native file dialog (ncruces/zenity; the Mac window sets its own via SetFilePicker), open browser (open_<os>.go)
internal/library/     show knowledge base: <appdata>/library/<show>.json (aliases, per-language glossary + episodes)
internal/apikey/      OPENAI_API_KEY → ~/.openai_key
internal/update/       GitHub Releases: latest version, verified download, replacing the running exe
internal/events/      Event/Sink: what jobs emit, what the server streams
web/index.html        the whole UI (Russian, vanilla JS, no build step), embedded via //go:embed.
                      Layout: toolbar / queue table / inspector / log drawer. State in `S`; one render().
                      Job state machine: streamJob → finishJob (always) or waitForServer (stream lost);
                      events from a stale stream are ignored by S.jobId. Options persisted in localStorage.
docs/                 README screenshots (demo data, never real file names or keys)
assets/               icon.svg (source: faceted walrus), icon.png (1024 px render of it, used for the exe icon)
archive/              legacy PS scripts + old CLI — local only, git-ignored, has its own go.mod
```

## Build & test

```powershell
.\build.ps1             # go generate + build with -H=windowsgui → subletool.exe (app window, no console)
.\build.ps1 -Console    # same with a console window, logs visible
go test ./...
go vet ./...
```

On a Mac (Go + Xcode command line tools):

```sh
bash scripts/build-mac-app.sh 0.0.0-dev   # dist/SubLETool.app + zip; the first run builds ffmpeg (a few minutes)
bash scripts/try-mac-app.sh               # opens it, checks the page loaded, quits it; DELETES the app's log first
SUBLETOOL_EXE_DIR="$PWD/dist/SubLETool.app/Contents/MacOS" go test ./internal/media -run BundledTools -v
```

`go generate ./...` writes `cmd/subletool/rsrc_windows_{amd64,arm64}.syso` from `assets/icon.png` (git-ignored; icon group ID 1,
which `WindowOptions.IconId` relies on).

## UI modes (cmd/subletool)

- Windows default: server in a goroutine + WebView2 window on the main goroutine (OS thread locked in `init`).
  Closing the window → `Server.Shutdown` cancels the job (kills ffmpeg) → exit. WebView2 profile: `%LOCALAPPDATA%\SubLETool\WebView2`.
  No WebView2 runtime → message box, fall back to the browser.
- `-browser` (default on Linux and for the bare macOS binary) / `-no-browser`: old behaviour, URL printed, Ctrl+C to stop.
- Release Windows builds use the GUI subsystem: `attachParentConsole` reconnects stdout to the launching terminal;
  with no console (Explorer), logs go to `%LOCALAPPDATA%\SubLETool\subletool.log` and fatal errors to a message box.
- File dialogs are attached to the window (`platform.SetDialogOwner`) so they open modal on top of it.
- `winextras_windows.go`: single instance (named mutex `Local\SubLETool.window`; a second window-mode start finds the
  window titled "SubLETool", restores/activates it and exits), close confirmation while `Server.Busy()` (window-proc
  subclass on WM_CLOSE), window placement saved to `<appdata>/window.json` on close and restored if still on a monitor.
- macOS (`window_darwin.go`): window mode is the default only inside a `.app` (`inBundle`). AppKit runs on the main thread and
  `terminate:` ends the process itself, so the server is stopped in `applicationWillTerminate:` through `beforeExit`.
  - Blocks received from the system (WebKit completion handlers) must be called with `callBlock`: purego's `Block.Invoke`
    works only for blocks made in Go and panics on others.
  - AppKit calls from server goroutines must hop to the main thread (see `pickFiles`).
  - The file dialog is `NSOpenPanel`, not zenity: its `osascript` dialog opened behind the window and outlived the app.
  - The Edit menu is what makes Cmd+C/V/X/A/Z work in the page. Only the app's own origin may load (`decidePolicyForNavigationAction`).
  - Size and position: `setFrameAutosaveName:` (NSUserDefaults of the bundle id). With Stage Manager macOS itself may shift the window.
  - No terminal (Finder) → log in `~/Library/Application Support/SubLETool/subletool.log`.
- Shortcuts: `platform.CreateShortcut` (WScript.Shell via PowerShell, paths passed in env vars) ← `/api/shortcut`.

- Everything must build with `CGO_ENABLED=0` for windows/linux/darwin × amd64/arm64 (CI checks via GoReleaser snapshot).
- `.syso` files must keep the `_windows_<arch>` suffix, otherwise they get linked into non-Windows builds and break them.
- ffmpeg/ffprobe: `media.findTool` takes `<exe dir>/ffmpeg/` first (macOS: also `Contents/Resources/ffmpeg/`), then PATH, then (macOS) the Homebrew folders. Windows releases come in two archives: plain and
  `_full` (with ffmpeg, pinned by version + sha256 in `scripts/fetch-ffmpeg.sh`; LGPL builds only, never GPL).
- macOS ffmpeg is built from source by `scripts/build-ffmpeg-macos.sh` (pinned version + sha256, LGPL only, universal). `configure` ignores
  unknown component names silently and wants its own ones (`movtext`, not `mov_text`); the BundledTools test catches that.
- `SubLETool.app` is signed ad hoc, not notarized: users allow it in System Settings → Privacy & Security. `CODESIGN_IDENTITY` switches to a real one.
- `.github/workflows/macos-app.yml` builds and tries the app on a Mac; `release.yml` calls it to add `subletool_<version>_macos.zip` to the release.
- Release: tag `vX.Y.Z` → `.github/workflows/release.yml` → GoReleaser; release notes = the `## [X.Y.Z]` section of CHANGELOG.md
  (the workflow fails if that section is missing).

## How it works

- Server listens on `127.0.0.1` (random port by default). `server.guard` protects everything:
  the browser is opened at `/?token=…`, which sets a `SameSite=Strict` session cookie and redirects to `/`;
  requests without the cookie, with a foreign `Origin`, or with a `Host` other than `127.0.0.1:port`/`localhost:port`
  get 403. The UI needs no changes for this — keep it that way (no token in JS).
- Long jobs (`/api/batch`) are POST endpoints that stream `text/event-stream`; the UI reads them with
  `fetch()` + `ReadableStream`, not `EventSource` (GET-only). `WriteTimeout` is 0 for SSE; keepalive every 20s.
- One job at a time (`Server.startJob`), `/api/cancel` cancels it; panics in jobs and in per-file goroutines
  (`safeGo`) become errors. SSE is written by one goroutine (`sseStream`) so a slow client never blocks the job.
- File paths: the API accepts only paths returned by `/api/browse` and `/api/browse-folder` (`checkPath`). A queue may mix videos
  and subtitle files; `/api/batch` rejects output collisions (`checkOutputs`), and clamps numeric options.
- A `translate.ErrFatal` error (bad key, quota, unknown model) cancels the whole batch via context cause.
- Folder scan (`media.ScanFolder`): each film/episode comes up once — skips translations into the target language, tracks extracted
  earlier, other language versions; `subs` = subtitles next to a video, used by the UI when the video has no text track.
- Queue in the UI: `groups()` = one per show season / film (`groupKey`); `syncFiles()` asks `/api/output-name` whether a translation
  already exists (`f.have`) → such files are skipped unless `f.again`; "Clear" during a job removes only finished files
  (`S.jobFiles` keeps the indexes for events).
- Endpoints: browse, browse-folder, status, probe, check-resume, output-name, batch (SSE), cancel, key, settings, models,
  estimate, shows, show-match, show (GET/POST), show-delete, show-merge, info, shortcut, preview, preview-save,
  show-rename, update, update-install, update-page.
- Self-update (`internal/update`, `server/update.go`, UI state `U`): GitHub is asked at most once a day (cache in
  `<appdata>/update.json`); if its API fails (60 anonymous requests/h per IP), the `releases/latest` redirect gives the version. Installing works only in window mode on Windows (`EnableSelfUpdate`): the plain zip → sha256 from
  checksums.txt → exe renamed to `.old`, new one put in place → window closed → `relaunch`. Only subletool.exe is replaced, so a
  release that needs a newer bundled ffmpeg must say so. Asset names in `.goreleaser.yaml` are part of this contract.
- UI options are stored server-side in `<appdata>/SubLETool/settings.json` (`/api/settings`), never in
  localStorage: the port is random, so every run is a new origin with empty storage.
- App data dir: `%LOCALAPPDATA%\SubLETool` (Windows) / `os.UserConfigDir()/SubLETool`; `migrateAppData` moves the
  pre-rename `SubTool` folder on first start.
- Event envelope: `{"type": "log|progress|done|error|file_status|file_progress", "message", "level", "pct", "file_index", "file_status"}`.
  `file_index` is 1-based so `omitempty` doesn't drop index 0. `Sink.ForFile` rewrites per-file progress/done.

## Translation

- Blocks are batched (`batch_size`), batches run in parallel (`parallel`), files in parallel (`file_parallel`);
  one shared `RateLimiter` (RPM) covers all of them. HTTP 429 waits for `Retry-After` and isn't counted as a failure.
- Exchange format (internal/translate/prompt.go): the model never sees SRT. Each request = developer prompt
  (rules + title from the file name + glossary JSON; identical for every batch of a file → prompt cache) and a user
  message `{"context":[…6 preceding source lines…],"lines":[{"id","text"}]}`; the answer is forced by a strict
  json_schema to `{"lines":[{"id","text"}]}`. Numbers/timestamps are re-attached locally (~half the tokens of SRT).
- `parseLines` validates ids/order/non-empty, cleans whitespace and `fixDashes` restores dialogue dashes to match the source.
- Glossary pass (`buildGlossary`): one request over the whole file before batching → characters (gender, spelling,
  forms of address), recurring terms, style. Saved in the progress file and reused on resume. Non-fatal on bad output.
- Reasoning effort: reasoning models get `none` (gpt-5.1+/gpt-6) or `low` (gpt-5, o-series, glossary pass); a value the
  API rejects is stepped down and remembered per model (`effortOverride`). Temperature only for gpt-4*/gpt-3.5*.
- Each chunk: 3 attempts, then split in half recursively (only for unusable model output, not for HTTP errors).
- `Options.Stats` collects token usage (input/cached/output/reasoning); logged at the end of a file.
- Estimate (`translate/estimate.go`, `/api/estimate`): token model calibrated on the live benchmark; prices in
  `translate.Prices` (official OpenAI Standard rates, `PricesDate`) — update them when OpenAI changes prices.
  Videos: mkvmerge statistics tags (`NUMBER_OF_FRAMES/BYTES`) from the probe, else duration × 12 cues/min.
- Show knowledge base (`internal/library`, `server/batch.go`): `/api/show-match` parses the file name (`ParseName`:
  name before SxxEyy/1x02, minus release tags) and matches normalized aliases (exact = confident, word-overlap =
  candidates). Batch items carry `show_id` or `show_name` (create) + `show_alias`. A batch runs in stages:
  resolve shows → extract all videos → one `BuildShowGlossary` per show over all its queued episodes, seeded with the
  library's relevant entries → `library.AddGlossary` (`Merge`: existing entries win, duplicates by name/rendering/first
  name dropped) → translate with `Options.Knowledge` (the file uses `Relevant()` entries, no own glossary pass) →
  `RecordEpisode`. Glossary `name`/`source` must stay in the source language (matching runs on the source text).
- Catalog editor (UI dialog `#catalog`, state `C`): edits a working copy, saves via POST /api/show (`library.Update`
  cleans rows, keeps episodes); merge = `library.MergeInto` (target wins). After changes the queue is re-matched.
- Preview (`server/preview.go`, UI `#preview`, state `P`): source/translation resolved from the picked path (+stream for
  videos) via `media.OutputPath`/`subs.OutputPath`; edits are row-index → text, saved with `JoinSRT` + BOM atomically.
  "Replace all" can also call `library.ReplaceRendering` (exact match on character renderings / term translations).
- Live season test: `internal/server/live_test.go` (tag `live`).
- Live benchmark against the real API: `internal/translate/live_test.go` (build tag `live`, costs money).
- Resume: `{file}.progress.json` (v2) stores translations per source block, keyed by a fingerprint of the source
  blocks + target language; only untranslated blocks are sent on rerun; deleted on success. Writes are atomic.
- API errors are `*translate.APIError`; 400/401/403/404 and `insufficient_quota` are fatal, 5xx retried with backoff.
- Output: `subs.OutputPath` strips a `.eng`/`.en` source suffix and appends `LangSuffix(lang)` — known language names
  (EN/RU) → ISO 639-1, codes pass through, unknown → sanitised lowercase. VTT/ASS input → `.srt` output.

## Conventions

- SRT: `ParseSRT` normalises line endings, `JoinSRT` writes `\r\n`.
- Written subtitle files and `~/.openai_key` are UTF-8 with BOM; BOM is stripped on read.
  Write the BOM as `"\xEF\xBB\xBF"` in Go source, never as a literal U+FEFF (compile error).
