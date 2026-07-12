package main

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type Word struct {
	ID       int64
	Armenian string
	Russian  string
	Source   string
}

type User struct {
	TelegramID int64
	Username   string
	FirstName  string
}

// InitDB initializes the database and creates the necessary tables.
func InitDB(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Create tables
	queries := []string{
		`CREATE TABLE IF NOT EXISTS words (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			armenian TEXT NOT NULL UNIQUE,
			russian TEXT NOT NULL,
			source TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS users (
			telegram_id INTEGER PRIMARY KEY,
			username TEXT,
			first_name TEXT,
			registered_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			last_active_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS quiz_series (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			telegram_id INTEGER NOT NULL,
			started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME,
			total_questions INTEGER DEFAULT 10,
			correct_answers INTEGER DEFAULT 0,
			is_random_trigger BOOLEAN DEFAULT 0,
			FOREIGN KEY(telegram_id) REFERENCES users(telegram_id)
		);`,
		`CREATE TABLE IF NOT EXISTS scheduler_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_type TEXT NOT NULL, -- 'weekly_stats' or 'random_quiz'
			telegram_id INTEGER NOT NULL,
			triggered_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			week_start TEXT NOT NULL, -- format: YYYY-WW (e.g. 2026-28)
			UNIQUE(event_type, telegram_id, week_start),
			FOREIGN KEY(telegram_id) REFERENCES users(telegram_id)
		);`,
		`CREATE TABLE IF NOT EXISTS scheduler_state (
			telegram_id INTEGER PRIMARY KEY,
			week_start TEXT NOT NULL,
			scheduled_day INTEGER NOT NULL,
			scheduled_hour INTEGER NOT NULL,
			triggered BOOLEAN DEFAULT 0,
			FOREIGN KEY(telegram_id) REFERENCES users(telegram_id)
		);`,
	}

	for _, query := range queries {
		if _, err := db.Exec(query); err != nil {
			return nil, fmt.Errorf("failed to execute query %q: %w", query, err)
		}
	}

	return db, nil
}

// InsertWord inserts a word or updates it if the Armenian text already exists.
func InsertWord(db *sql.DB, armenian, russian, source string) error {
	query := `
	INSERT INTO words (armenian, russian, source) 
	VALUES (?, ?, ?)
	ON CONFLICT(armenian) DO UPDATE SET 
		russian = excluded.russian,
		source = excluded.source;`
	_, err := db.Exec(query, armenian, russian, source)
	return err
}

// GetRandomWords retrieves count random words from the words table.
func GetRandomWords(db *sql.DB, count int) ([]Word, error) {
	query := `SELECT id, armenian, russian, COALESCE(source, '') FROM words ORDER BY RANDOM() LIMIT ?`
	rows, err := db.Query(query, count)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var words []Word
	for rows.Next() {
		var w Word
		if err := rows.Scan(&w.ID, &w.Armenian, &w.Russian, &w.Source); err != nil {
			return nil, err
		}
		words = append(words, w)
	}
	return words, nil
}

// GetIncorrectOptions gets other random Russian translations as distractors.
func GetIncorrectOptions(db *sql.DB, correctRussian string, count int) ([]string, error) {
	query := `
	SELECT DISTINCT russian 
	FROM words 
	WHERE russian != ? 
	ORDER BY RANDOM() 
	LIMIT ?`
	rows, err := db.Query(query, correctRussian, count)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var options []string
	for rows.Next() {
		var opt string
		if err := rows.Scan(&opt); err != nil {
			return nil, err
		}
		options = append(options, opt)
	}
	return options, nil
}

// RegisterUser registers a Telegram user or updates their username/first name.
func RegisterUser(db *sql.DB, telegramID int64, username, firstName string) error {
	query := `
	INSERT INTO users (telegram_id, username, first_name, last_active_at)
	VALUES (?, ?, ?, CURRENT_TIMESTAMP)
	ON CONFLICT(telegram_id) DO UPDATE SET
		username = excluded.username,
		first_name = excluded.first_name,
		last_active_at = CURRENT_TIMESTAMP;`
	_, err := db.Exec(query, telegramID, username, firstName)
	return err
}

// GetUsers returns all registered users.
func GetUsers(db *sql.DB) ([]User, error) {
	query := `SELECT telegram_id, COALESCE(username, ''), COALESCE(first_name, '') FROM users`
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.TelegramID, &u.Username, &u.FirstName); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, nil
}

// StartQuizSeries starts a new quiz series and returns its ID.
func StartQuizSeries(db *sql.DB, telegramID int64, totalQuestions int, isRandomTrigger bool) (int64, error) {
	query := `
	INSERT INTO quiz_series (telegram_id, total_questions, is_random_trigger)
	VALUES (?, ?, ?)`
	res, err := db.Exec(query, telegramID, totalQuestions, isRandomTrigger)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// CompleteQuizSeries updates a quiz series with its final score.
func CompleteQuizSeries(db *sql.DB, seriesID int64, correctAnswers int) error {
	query := `
	UPDATE quiz_series
	SET completed_at = CURRENT_TIMESTAMP, correct_answers = ?
	WHERE id = ?`
	_, err := db.Exec(query, correctAnswers, seriesID)
	return err
}

// GetWeeklyUserStats retrieves the number of completed series and the best score of a user for the current week.
// The start of the week is passed in.
func GetWeeklyUserStats(db *sql.DB, telegramID int64, startOfWeek time.Time) (int, int, error) {
	query := `
	SELECT COUNT(*), COALESCE(MAX(correct_answers), 0)
	FROM quiz_series
	WHERE telegram_id = ? 
	  AND completed_at IS NOT NULL
	  AND completed_at >= ?`
	
	var count, bestScore int
	err := db.QueryRow(query, telegramID, startOfWeek.Format("2006-01-02 15:04:05")).Scan(&count, &bestScore)
	if err != nil {
		return 0, 0, err
	}
	return count, bestScore, nil
}

// GetLifetimeUserStats returns the lifetime completed series count.
func GetLifetimeUserStats(db *sql.DB, telegramID int64) (int, error) {
	query := `SELECT COUNT(*) FROM quiz_series WHERE telegram_id = ? AND completed_at IS NOT NULL`
	var count int
	err := db.QueryRow(query, telegramID).Scan(&count)
	return count, err
}

// LogSchedulerEvent attempts to log a scheduler event to prevent duplicates.
// Returns true if successfully logged, false if it was already logged for this week (violates unique constraint).
func LogSchedulerEvent(db *sql.DB, eventType string, telegramID int64, weekStart string) (bool, error) {
	query := `
	INSERT INTO scheduler_log (event_type, telegram_id, week_start)
	VALUES (?, ?, ?)`
	_, err := db.Exec(query, eventType, telegramID, weekStart)
	if err != nil {
		// Return false if there's a constraint violation
		return false, nil
	}
	return true, nil
}

// GetSchedulerState gets the random weekly quiz scheduled state for a user.
func GetSchedulerState(db *sql.DB, telegramID int64) (string, int, int, bool, error) {
	query := `
	SELECT week_start, scheduled_day, scheduled_hour, triggered
	FROM scheduler_state
	WHERE telegram_id = ?`
	var weekStart string
	var day, hour int
	var triggered bool
	err := db.QueryRow(query, telegramID).Scan(&weekStart, &day, &hour, &triggered)
	if err != nil {
		return "", 0, 0, false, err
	}
	return weekStart, day, hour, triggered, nil
}

// SaveSchedulerState saves or updates the scheduled quiz state for a user.
func SaveSchedulerState(db *sql.DB, telegramID int64, weekStart string, day int, hour int) error {
	query := `
	INSERT INTO scheduler_state (telegram_id, week_start, scheduled_day, scheduled_hour, triggered)
	VALUES (?, ?, ?, ?, 0)
	ON CONFLICT(telegram_id) DO UPDATE SET
		week_start = excluded.week_start,
		scheduled_day = excluded.scheduled_day,
		scheduled_hour = excluded.scheduled_hour,
		triggered = 0;`
	_, err := db.Exec(query, telegramID, weekStart, day, hour)
	return err
}

// MarkSchedulerStateTriggered marks the scheduled quiz as triggered.
func MarkSchedulerStateTriggered(db *sql.DB, telegramID int64) error {
	query := `UPDATE scheduler_state SET triggered = 1 WHERE telegram_id = ?`
	_, err := db.Exec(query, telegramID)
	return err
}
