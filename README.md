# Armenian Learning Telegram Bot & CLI

A Go-based Telegram bot and CLI tool to help you learn Armenian by reading sentence/word pairs, playing interactive quizzes, and tracking your progress.

## Features
- **CLI Word Uploader**: Upload pairs of Armenian and Russian text from matching raw line-by-line files.
- **Native Telegram Quizzes**: Interactive multiple-choice quizzes that you can answer directly inside the Telegram chat.
- **Weekly Progress Report**: Automatically sends a summary of your completed quiz series and best score every Sunday at 20:00 (8:00 PM).
- **Spontaneous Quiz Prompts**: Triggers a random weekly quiz at a random day (Monday–Saturday) and hour (9:00–21:00) to keep you on your toes.
- **Progress Tracking**: Track your active series and view your weekly/lifetime stats anytime using `/stats`.

---

## Installation & Setup

1. **Prerequisites**: Go 1.25+ (installed locally at `~/.local/go/bin/go`).
2. **Build the Binary**:
   ```bash
   go build -o dict .
   ```

---

## CLI Word Uploads

The CLI tool accepts two separate text files where line $N$ of the Armenian file corresponds to the translation on line $N$ of the Russian file.

### Usage:
```bash
./dict upload <armenian_file_path> <russian_file_path> [source_name]
```

### Example:
```bash
./dict upload "../words/rooster/1 - hy - Լինում է չի լինում մի.txt.txt" "../words/rooster/1 - ru - Было ли не было жил один.txt" "rooster"
```

## Vocabulary Bundles & JSON Backup

To attach per-line vocabulary words (lemmas, Russian translations, word types, exact surface forms, and notes) for `/trainset` and keep a git-friendly JSON backup of the database:

1. **Generate a skeleton bundle + extraction prompt from `.txt` files**:
   ```bash
   ./dict extract <armenian_file_path> <russian_file_path> [source_name] [-o output.bundle.json]
   ```
2. **Import/upsert a filled JSON bundle into SQLite** (preserves existing line IDs and story progress):
   ```bash
   ./dict import ../words/rooster/rooster.bundle.json
   ```
3. **Export the database (or a single source) to a JSON backup file**:
   ```bash
   ./dict export backup.json [source_filter]
   ```

---

## Telegram Bot Commands

To start the bot, obtain a bot token from [@BotFather](https://t.me/BotFather) on Telegram, set the `TELEGRAM_BOT_TOKEN` environment variable, and run the binary:

```bash
export TELEGRAM_BOT_TOKEN="your_telegram_bot_token"
./dict bot
```

### Supported Commands:
- `/start` - Register your account and see the welcome message.
- `/quiz [story|random]` - Start a quiz series in your current mode (default: sequential `story` mode, 10 questions per chapter; score 70%+ to unlock the next chapter).
- `/trainset` *(reply to any quiz poll)* - Start an independent side quiz practicing the individual vocabulary words from that line without interrupting your main quiz or weekly `/stats`.
- `/mode [story|random]` - Switch between sequential `story` mode (default) and `random` mode (or toggle with `/mode`).
- `/stats` - View your learning stats (series completed, best score this week, lifetime total).
- `/help` - List available commands.

---

## Project Structure
- [main.go](file:///home/debian/dict/main.go): CLI router and command-line parser.
- [db.go](file:///home/debian/dict/db.go): SQLite database schema (CGo-free via `modernc.org/sqlite`) and helper functions.
- [bot.go](file:///home/debian/dict/bot.go): Telegram bot logic, command handlers, and native poll callback processor.
- [scheduler.go](file:///home/debian/dict/scheduler.go): Background scheduler for weekly stats reports and random weekly quiz invitations.
- [dictionary.db](file:///home/debian/dict/dictionary.db): SQLite database containing your words and quiz logs.
