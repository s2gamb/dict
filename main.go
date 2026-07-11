package main

import (
	"database/sql"
	"log"

	_ "github.com/mattn/go-sqlite3"
)

func main() {
	db, err := sql.Open("sqlite3", "./dictionary.db")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	sqlStmt := `
	CREATE TABLE IF NOT EXISTS words (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		armenian TEXT,
		russian TEXT,
		source TEXT
	);`
	_, err = db.Exec(sqlStmt)
	if err != nil {
		log.Fatal(err)
	}
	stmt, _ := db.Prepare("INSERT INTO words(armenian, russian, source) values(?,?,?)")
	stmt.Exec("Աքլոր", "Петух", "rooster")
	stmt.Exec("Ոսկի", "Золото", "rooster")
}
