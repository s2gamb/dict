package main

import (
	"bufio"
	"database/sql"
	"fmt"
	"log"
	"os"
	"strings"

	_ "modernc.org/sqlite"
)

func main() {
	if len(os.Args) < 2 {
		printUsageAndExit()
	}

	dbPath := "./dictionary.db"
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

	hyFile, err := os.Open(armenianPath)
	if err != nil {
		log.Fatalf("Error opening Armenian file: %v", err)
	}
	defer hyFile.Close()

	ruFile, err := os.Open(russianPath)
	if err != nil {
		log.Fatalf("Error opening Russian file: %v", err)
	}
	defer ruFile.Close()

	var hyLines []string
	var ruLines []string

	hyScanner := bufio.NewScanner(hyFile)
	for hyScanner.Scan() {
		line := strings.TrimSpace(hyScanner.Text())
		if line != "" {
			hyLines = append(hyLines, line)
		}
	}

	ruScanner := bufio.NewScanner(ruFile)
	for ruScanner.Scan() {
		line := strings.TrimSpace(ruScanner.Text())
		if line != "" {
			ruLines = append(ruLines, line)
		}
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

func printUsageAndExit() {
	fmt.Println("Usage:")
	fmt.Println("  go run . bot                             - Start the Telegram Bot")
	fmt.Println("  go run . upload <hy_file> <ru_file> [src]- Upload words from matching line files")
	os.Exit(1)
}
