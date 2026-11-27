package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"

	_ "modernc.org/sqlite"
)

func main() {
	if len(os.Args) < 2 {
		printUsageAndExit()
	}

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = "./dictionary.db"
	}
	db, err := InitDB(dbPath)
	if err != nil {
		log.Fatalf("Database initialization failed: %v", err)
	}
	defer db.Close()

	switch os.Args[1] {
	case "bot":
		token := os.Getenv("TELEGRAM_BOT_TOKEN")
		if token == "" {
			log.Fatal("Error: TELEGRAM_BOT_TOKEN environment variable is not set")
		}
		log.Println("Starting Telegram Bot...")
		if err := StartBot(token, db); err != nil {
			log.Fatalf("Bot execution failed: %v", err)
		}
	case "upload":
		handleUploadCommand(db, os.Args[2:])
	case "extract":
		handleExtractCommand(os.Args[2:])
	case "import":
		handleImportCommand(db, os.Args[2:])
	case "export":
		handleExportCommand(db, os.Args[2:])
	default:
		printUsageAndExit()
	}
}

func handleUploadCommand(db *sql.DB, args []string) {
	if len(args) < 2 {
		log.Fatal("Usage: upload <armenian_file_path> <russian_file_path> [source_name]")
	}

	armenianPath := args[0]
	russianPath := args[1]
	source := "file"
	if len(args) >= 3 {
		source = args[2]
	}

	hyLines, err := ReadNonEmptyLines(armenianPath)
	if err != nil {
		log.Fatalf("Error reading Armenian file: %v", err)
	}
	ruLines, err := ReadNonEmptyLines(russianPath)
	if err != nil {
		log.Fatalf("Error reading Russian file: %v", err)
	}

	if len(hyLines) != len(ruLines) {
		log.Fatalf("Error: File line counts do not match. Armenian file has %d lines, Russian file has %d lines.", len(hyLines), len(ruLines))
	}

	if len(hyLines) == 0 {
		log.Fatal("Error: Files are empty.")
	}

	tx, err := db.Begin()
	if err != nil {
		log.Fatalf("Error starting transaction: %v", err)
	}

	insertedCount := 0
	for i := 0; i < len(hyLines); i++ {
		query := `
		INSERT INTO words (armenian, russian, source) 
		VALUES (?, ?, ?)
		ON CONFLICT(armenian) DO UPDATE SET 
			russian = excluded.russian,
			source = excluded.source;`
		_, err = tx.Exec(query, hyLines[i], ruLines[i], source)
		if err != nil {
			tx.Rollback()
			log.Fatalf("Error inserting word at line %d (%s -> %s): %v", i+1, hyLines[i], ruLines[i], err)
		}
		insertedCount++
	}

	if err := tx.Commit(); err != nil {
		log.Fatalf("Error committing transaction: %v", err)
	}

	fmt.Printf("Successfully uploaded %d words (source: %s).\n", insertedCount, source)
}

func handleImportCommand(db *sql.DB, args []string) {
	if len(args) < 1 {
		log.Fatal("Usage: import <bundle.json>")
	}
	bundlePath := args[0]
	bundle, err := LoadBundle(bundlePath)
	if err != nil {
		log.Fatalf("Error loading bundle: %v", err)
	}
	linesCount, vocabCount, err := ImportBundle(db, bundle)
	if err != nil {
		log.Fatalf("Error importing bundle: %v", err)
	}
	fmt.Printf("Successfully imported %d lines and %d word links from %s.\n", linesCount, vocabCount, bundlePath)
}

func handleExportCommand(db *sql.DB, args []string) {
	if len(args) < 1 {
		log.Fatal("Usage: export <backup.json> [source_filter]")
	}
	outPath := args[0]
	sourceFilter := ""
	if len(args) >= 2 {
		sourceFilter = args[1]
	}
	bundle, err := ExportBundle(db, sourceFilter)
	if err != nil {
		log.Fatalf("Error exporting bundle: %v", err)
	}
	if err := SaveBundle(outPath, bundle); err != nil {
		log.Fatalf("Error saving backup file: %v", err)
	}
	fmt.Printf("Successfully exported %d lines to %s.\n", len(bundle.Lines), outPath)
}

func printUsageAndExit() {
	fmt.Println("Usage:")
	fmt.Println("  go run . bot                                          - Start the Telegram Bot")
	fmt.Println("  go run . upload <hy_file> <ru_file> [src]             - Upload lines from matching text files")
	fmt.Println("  go run . extract <hy_file> <ru_file> [src] [-o out]   - Generate skeleton bundle JSON & extraction prompt")
	fmt.Println("  go run . import <bundle.json>                         - Import/upsert lines and vocabulary from JSON bundle")
	fmt.Println("  go run . export <backup.json> [src]                   - Export database lines and vocabulary to JSON backup")
	os.Exit(1)
}
