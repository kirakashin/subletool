# CLAUDE.md

Guidance for Claude Code when working in this repository.

## What this is

SubTool — a single Go binary with an embedded web UI that extracts subtitles from video files (ffprobe/ffmpeg)
and translates them via the OpenAI API. Runs on Windows, macOS, Linux. Plan: `ROADMAP.md`.
History: `CHANGELOG.md` — add an entry under `[Unreleased]` for every user-visible change.

## Layout

```
cmd/subtool/          entry point: flags, start server, open browser; //go:generate for the Windows icon
internal/subs/        SRT/VTT/ASS parsing, validation, output file naming (pure, well tested)
internal/translate/   OpenAI client, rate limiter, batching/retry/split, resume (.progress.json)
internal/media/       ffprobe/ffmpeg: list and extract subtitle streams
internal/server/      HTTP server, security guard, SSE job runner, handlers
internal/platform/    native file dialog (ncruces/zenity), open browser (open_<os>.go)
internal/apikey/      OPENAI_API_KEY → ~/.openai_key
internal/events/      Event/Sink: what jobs emit, what the server streams
web/index.html        the whole UI, embedded via //go:embed
assets/               icon.png (source), icon.ico
archive/              legacy PS scripts + old CLI — local only, git-ignored, has its own go.mod
```

## Build & test

```powershell
go generate ./...                       # cmd/subtool/rsrc_windows_{amd64,arm64}.syso from assets/icon.png (git-ignored)
go build -o subtool.exe ./cmd/subtool
go test ./...
go vet ./...
```

- Everything must build with `CGO_ENABLED=0` for windows/linux/darwin × amd64/arm64 (CI checks via GoReleaser snapshot).
- `.syso` files must keep the `_windows_<arch>` suffix, otherwise they get linked into non-Windows builds and break them.
- Release: tag `vX.Y.Z` → `.github/workflows/release.yml` → GoReleaser; release notes = the `## [X.Y.Z]` section of CHANGELOG.md
  (the workflow fails if that section is missing).

## How it works

- Server listens on `127.0.0.1` (random port by default). `server.guard` protects everything:
  the browser is opened at `/?token=…`, which sets a `SameSite=Strict` session cookie and redirects to `/`;
  requests without the cookie, with a foreign `Origin`, or with a `Host` other than `127.0.0.1:port`/`localhost:port`
  get 403. The UI needs no changes for this — keep it that way (no token in JS).
- Long jobs (`/api/batch`) are POST endpoints that stream `text/event-stream`; the UI reads them with
  `fetch()` + `ReadableStream`, not `EventSource` (GET-only). `WriteTimeout` is 0 for SSE; keepalive every 20s.
- One job at a time (`Server.startJob`), `/api/cancel` cancels it; panics in jobs become SSE error events.
- Event envelope: `{"type": "log|progress|done|error|file_status|file_progress", "message", "level", "pct", "file_index", "file_status"}`.
  `file_index` is 1-based so `omitempty` doesn't drop index 0. `Sink.ForFile` rewrites per-file progress/done.

## Translation

- Blocks are batched (`batch_size`), batches run in parallel (`parallel`), files in parallel (`file_parallel`);
  one shared `RateLimiter` (RPM) covers all of them. HTTP 429 waits for `Retry-After` and isn't counted as a failure.
- Each chunk: 2 attempts, then split in half recursively down to single blocks.
- Validation: same block count, numbers and timestamps as the source.
- `gpt-5*` models: `temperature` is omitted from the request.
- Resume: each finished batch is saved to `{file}.progress.json`; reruns skip them; deleted on success.
- Output: `subs.OutputPath` strips a `.eng`/`.en` source suffix and appends `LangSuffix(lang)` — known language names
  (EN/RU) → ISO 639-1, codes pass through, unknown → sanitised lowercase. VTT/ASS input → `.srt` output.

## Conventions

- SRT: `ParseSRT` normalises line endings, `JoinSRT` writes `\r\n`.
- Written subtitle files and `~/.openai_key` are UTF-8 with BOM; BOM is stripped on read.
  Write the BOM as `"\xEF\xBB\xBF"` in Go source, never as a literal U+FEFF (compile error).
