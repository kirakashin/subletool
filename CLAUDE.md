# CLAUDE.md

Guidance for Claude Code when working in this repository.

## What this is

SubTool — a single Go binary with an embedded web UI that extracts subtitles from video files (ffprobe/ffmpeg)
and translates them via the OpenAI API. Plan: `ROADMAP.md`. History: `CHANGELOG.md` — add an entry under
`[Unreleased]` for every user-visible change.

## Layout

- `main.go` — everything server-side (SRT/VTT/ASS parsing, OpenAI client, ffmpeg, HTTP/SSE server).
- `index.html` — the whole UI, embedded via `//go:embed`.
- `main_test.go` — tests (`go test ./...`).
- `assets/icon.png` (source), `assets/icon.ico` → `rsrc_windows_amd64.syso` (Windows exe icon).
  The `_windows_amd64` suffix is required: an unsuffixed `.syso` is linked on every GOOS and breaks darwin/arm64 builds.
- `archive/` — legacy PowerShell scripts and the old CLI; local only, git-ignored.

## Build

```powershell
go build -o subtool.exe .
go test ./...
# regenerate the icon resource (rsrc: go install github.com/akavel/rsrc@latest)
rsrc -ico assets/icon.ico -o rsrc_windows_amd64.syso
```

Cross-compile check (all must pass, CGO off): `GOOS=windows|linux|darwin`, `GOARCH=amd64|arm64`.

## How it works

- HTTP server on a random free port (`127.0.0.1:0`), browser opened via `cmd /c start` (Windows-only for now).
- `/api/browse` shows a native file dialog by spawning PowerShell + WinForms (Windows-only for now).
- Long jobs (`/api/batch`) are POST endpoints that stream `text/event-stream`; the client reads them with
  `fetch()` + `ReadableStream`, not `EventSource` (GET-only). `WriteTimeout` is intentionally 0 for SSE.
- One job at a time: global `jobRunning` + `jobCancel`; `/api/cancel` cancels. `runSSEJob` recovers panics
  and forwards them as SSE error events.
- SSE envelope: `{"type": "log|progress|done|error|file_status|file_progress", "message", "level", "pct", "file_index", "file_status"}`.
  `file_index` is 1-based so that `omitempty` doesn't drop index 0.

## Translation

- Blocks are batched (`batch_size`), batches run in parallel (`parallel`), files run in parallel (`file_parallel`);
  one shared RPM token bucket covers all of them. HTTP 429 waits for `Retry-After` and doesn't count as a failure.
- Each batch: 2 attempts, then split in half recursively down to single blocks.
- Validation: translated output must keep the same block count, numbers and timestamps.
- `gpt-5*` models: `temperature` is omitted from the request.
- Resume: after each batch, results go to `{file}.progress.json` (`{"total": N, "batches": {"batch-1": "..."}}`);
  completed batches are skipped on rerun; the file is deleted on success.
- Output name: `outputName()` strips a `.eng`/`.en` source suffix and appends `langSuffix(lang)` — known language
  names (EN/RU) → ISO 639-1 code, codes pass through, unknown names → sanitised lowercase.
- VTT/ASS inputs are converted to SRT (ASS override tags stripped); output is always `.srt`.

## Conventions

- SRT: blocks separated by blank lines; `parseSRT` normalises line endings, `joinSRT` writes `\r\n`.
- All written subtitle files and `~/.openai_key` are UTF-8 with BOM; BOM is stripped on read.
- API key priority: `OPENAI_API_KEY` env → `~/.openai_key`.
