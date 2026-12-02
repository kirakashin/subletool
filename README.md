# SubLETool

**Sub**title **L**anguage **E**xchange **Tool** — «саблезуб» для субтитров.

Извлекает субтитры из видео и переводит их через OpenAI API. Один исполняемый файл.
На Windows открывается собственным окном (WebView2), на macOS и Linux — в браузере.

- Извлечение дорожек субтитров из MKV/MP4/… через `ffmpeg` (SRT, ASS/SSA, WebVTT, PGS, VobSub)
- Перевод SRT / VTT / ASS на любой язык: батчи, параллельные запросы, повторы, проверка таймкодов
- Пакетная обработка нескольких файлов, лимит запросов в минуту
- Докачка: прерванный перевод продолжается с места остановки

Результат кладётся рядом с исходником: `Movie.sub.1.eng.srt` → `Movie.sub.1.ru.srt`
(суффикс берётся из выбранного языка: German → `.de`, Japanese → `.ja`, можно ввести код напрямую).

## Установка

Скачать архив под свою систему из [Releases](../../releases), распаковать, запустить `subletool`.

- **macOS**: файл не подписан. При первом запуске: `xattr -d com.apple.quarantine ./subletool`, затем `./subletool`.
- **Linux**: для окна выбора файлов нужен `zenity` (или `kdialog`) — на большинстве десктопов он уже есть.

Также нужно:
- `ffmpeg` и `ffprobe` в `PATH` (только для извлечения):
  `winget install ffmpeg` / `brew install ffmpeg` / `sudo apt install ffmpeg`
- Ключ OpenAI: вводится в интерфейсе, либо переменная `OPENAI_API_KEY`, либо файл `~/.openai_key`

## Запуск

```
subletool                 # Windows: окно приложения; macOS/Linux: браузер
subletool -browser        # открыть в браузере вместо окна
subletool -no-browser     # только напечатать ссылку
subletool -port 8080      # фиксированный порт вместо случайного
subletool -version
```

Сервер слушает только `127.0.0.1` и пускает лишь по ссылке со случайным токеном, которую печатает при старте,
так что другие сайты в браузере не могут до него достучаться.

## Сборка из исходников

Нужен Go (версия — в `go.mod`).

```sh
.\build.ps1                         # Windows: иконка + окно без консоли → subletool.exe
.\build.ps1 -Console                # то же, но с консолью (видно логи)
go build -o subletool ./cmd/subletool   # macOS / Linux
go test ./...
```

Без консоли логи пишутся в `%LOCALAPPDATA%\SubLETool\subletool.log`.

Релиз: запушить тег `vX.Y.Z` — GitHub Actions соберёт все платформы через GoReleaser
и возьмёт описание из соответствующего раздела [CHANGELOG.md](CHANGELOG.md).

План — в [ROADMAP.md](ROADMAP.md).
