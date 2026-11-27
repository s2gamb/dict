package main

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

const (
	QuizModeStory      = "story"
	QuizModeRandom     = "random"
	DefaultQuizMode    = QuizModeStory
	ChapterSize        = 10
	StoryPassThreshold = 0.7
)

// IsChapterPassed returns true when the score meets or exceeds StoryPassThreshold.
func IsChapterPassed(correct, total int) bool {
	if total <= 0 {
		return false
	}
	return float64(correct)/float64(total) >= StoryPassThreshold
}

type Word struct {
	ID       int64
	Armenian string
	Russian  string
	Source   string
}

type LineVocabItem struct {
	VocabID     int64
	Lemma       string
	Translation string
	WordType    string
	SurfaceForm string
	Note        string
	Position    int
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
			quiz_mode TEXT NOT NULL DEFAULT 'story',
			story_cursor INTEGER NOT NULL DEFAULT 0,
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
		`CREATE TABLE IF NOT EXISTS vocab_words (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			lemma TEXT NOT NULL UNIQUE,
			translation TEXT NOT NULL,
			word_type TEXT NOT NULL DEFAULT 'other',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS line_vocab (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			line_id INTEGER NOT NULL,
			vocab_id INTEGER NOT NULL,
			surface_form TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			position INTEGER NOT NULL DEFAULT 0,
			UNIQUE(line_id, vocab_id, surface_form),
			FOREIGN KEY(line_id) REFERENCES words(id) ON DELETE CASCADE,
			FOREIGN KEY(vocab_id) REFERENCES vocab_words(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS sent_polls (
			chat_id INTEGER NOT NULL,
			message_id INTEGER NOT NULL,
			line_id INTEGER NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY(chat_id, message_id),
			FOREIGN KEY(line_id) REFERENCES words(id) ON DELETE CASCADE
		);`,
	}

	for _, query := range queries {
		if _, err := db.Exec(query); err != nil {
			return nil, fmt.Errorf("failed to execute query %q: %w", query, err)
		}
	}

	// Migrate existing users table if created before quiz_mode / story_cursor were added
	if err := ensureColumnExists(db, "users", "quiz_mode", "TEXT NOT NULL DEFAULT 'story'"); err != nil {
		return nil, err
	}
	if err := ensureColumnExists(db, "users", "story_cursor", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return nil, err
	}

	return db, nil
}

func ensureColumnExists(db *sql.DB, table, column, colDef string) error {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("failed to inspect table %s: %w", table, err)
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			return fmt.Errorf("failed to scan pragma table_info for %s: %w", table, err)
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	_, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colDef))
	if err != nil {
		return fmt.Errorf("failed to add column %s.%s: %w", table, column, err)
	}
	return nil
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

// GetSequentialWords retrieves up to count words in ascending ID order starting strictly after afterID.
func GetSequentialWords(db *sql.DB, afterID int64, count int) ([]Word, error) {
	query := `SELECT id, armenian, russian, COALESCE(source, '') FROM words WHERE id > ? ORDER BY id ASC LIMIT ?`
	rows, err := db.Query(query, afterID, count)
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
	return words, rows.Err()
}

// HasWordsAfter reports whether any words exist with an ID greater than afterID.
func HasWordsAfter(db *sql.DB, afterID int64) (bool, error) {
	var exists bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM words WHERE id > ?)`, afterID).Scan(&exists)
	return exists, err
}

// GetTotalWordsCount returns the total number of words in the dictionary.
func GetTotalWordsCount(db *sql.DB) (int, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM words`).Scan(&count)
	return count, err
}

// GetStoryChapterNumber computes the 1-based chapter number for the next chapter after afterID.
func GetStoryChapterNumber(db *sql.DB, afterID int64, chapterSize int) (int, error) {
	if chapterSize <= 0 {
		chapterSize = ChapterSize
	}
	var passedCount int
	err := db.QueryRow(`SELECT COUNT(*) FROM words WHERE id <= ?`, afterID).Scan(&passedCount)
	if err != nil {
		return 1, err
	}
	return (passedCount / chapterSize) + 1, nil
}

// GetUserQuizSettings returns the user's quiz mode and story cursor (defaulting to DefaultQuizMode and 0).
func GetUserQuizSettings(db *sql.DB, telegramID int64) (string, int64, error) {
	query := `SELECT COALESCE(NULLIF(quiz_mode, ''), ?), COALESCE(story_cursor, 0) FROM users WHERE telegram_id = ?`
	var mode string
	var cursor int64
	err := db.QueryRow(query, DefaultQuizMode, telegramID).Scan(&mode, &cursor)
	if err == sql.ErrNoRows {
		return DefaultQuizMode, 0, nil
	}
	if err != nil {
		return DefaultQuizMode, 0, err
	}
	if mode != QuizModeStory && mode != QuizModeRandom {
		mode = DefaultQuizMode
	}
	return mode, cursor, nil
}

// SetUserQuizMode updates the user's preferred quiz mode.
func SetUserQuizMode(db *sql.DB, telegramID int64, mode string) error {
	query := `UPDATE users SET quiz_mode = ? WHERE telegram_id = ?`
	_, err := db.Exec(query, mode, telegramID)
	return err
}

// SetUserStoryCursor updates the user's sequential story progress cursor.
func SetUserStoryCursor(db *sql.DB, telegramID int64, cursor int64) error {
	query := `UPDATE users SET story_cursor = ? WHERE telegram_id = ?`
	_, err := db.Exec(query, cursor, telegramID)
	return err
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

// ImportBundle upserts lines, canonical vocabulary words, and line-word links in a single transaction.
// Existing line IDs in the words table are preserved so story_cursor progress stays intact.
func ImportBundle(db *sql.DB, bundle *StoryBundle) (int, int, error) {
	if err := ValidateAndNormalizeBundle(bundle); err != nil {
		return 0, 0, err
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback()

	linesCount := 0
	vocabLinksCount := 0

	for _, line := range bundle.Lines {
		_, err := tx.Exec(`
			INSERT INTO words (armenian, russian, source)
			VALUES (?, ?, ?)
			ON CONFLICT(armenian) DO UPDATE SET
				russian = excluded.russian,
				source = excluded.source;`,
			line.Armenian, line.Russian, line.Source,
		)
		if err != nil {
			return 0, 0, fmt.Errorf("failed to upsert line %q: %w", line.Armenian, err)
		}

		var lineID int64
		if err := tx.QueryRow(`SELECT id FROM words WHERE armenian = ?`, line.Armenian).Scan(&lineID); err != nil {
			return 0, 0, fmt.Errorf("failed to fetch line id for %q: %w", line.Armenian, err)
		}
		linesCount++

		// Replace line_vocab links for this line if words are provided in the bundle.
		if len(line.Words) > 0 {
			if _, err := tx.Exec(`DELETE FROM line_vocab WHERE line_id = ?`, lineID); err != nil {
				return 0, 0, fmt.Errorf("failed to clear line_vocab for line %d: %w", lineID, err)
			}

			for pos, w := range line.Words {
				_, err := tx.Exec(`
					INSERT INTO vocab_words (lemma, translation, word_type)
					VALUES (?, ?, ?)
					ON CONFLICT(lemma) DO UPDATE SET
						translation = excluded.translation,
						word_type = excluded.word_type;`,
					w.Lemma, w.Translation, w.Type,
				)
				if err != nil {
					return 0, 0, fmt.Errorf("failed to upsert vocab word %q: %w", w.Lemma, err)
				}

				var vocabID int64
				if err := tx.QueryRow(`SELECT id FROM vocab_words WHERE lemma = ?`, w.Lemma).Scan(&vocabID); err != nil {
					return 0, 0, fmt.Errorf("failed to fetch vocab id for %q: %w", w.Lemma, err)
				}

				_, err = tx.Exec(`
					INSERT INTO line_vocab (line_id, vocab_id, surface_form, note, position)
					VALUES (?, ?, ?, ?, ?)
					ON CONFLICT(line_id, vocab_id, surface_form) DO UPDATE SET
						note = excluded.note,
						position = excluded.position;`,
					lineID, vocabID, w.SurfaceForm, w.Note, pos,
				)
				if err != nil {
					return 0, 0, fmt.Errorf("failed to link vocab %q to line %d: %w", w.Lemma, lineID, err)
				}
				vocabLinksCount++
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, fmt.Errorf("failed to commit bundle import: %w", err)
	}
	return linesCount, vocabLinksCount, nil
}

// ExportBundle exports lines and their linked vocabulary words into a StoryBundle.
// If sourceFilter is non-empty, only lines with that source are exported.
func ExportBundle(db *sql.DB, sourceFilter string) (*StoryBundle, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if sourceFilter != "" {
		rows, err = db.Query(`SELECT id, armenian, russian, COALESCE(source, '') FROM words WHERE source = ? ORDER BY id ASC`, sourceFilter)
	} else {
		rows, err = db.Query(`SELECT id, armenian, russian, COALESCE(source, '') FROM words ORDER BY id ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	bundle := &StoryBundle{
		Version: CurrentBundleVersion,
		Source:  sourceFilter,
		Lines:   []BundleLine{},
	}

	var words []Word
	for rows.Next() {
		var w Word
		if err := rows.Scan(&w.ID, &w.Armenian, &w.Russian, &w.Source); err != nil {
			return nil, err
		}
		words = append(words, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, w := range words {
		items, err := GetLineVocab(db, w.ID)
		if err != nil {
			return nil, err
		}
		bLine := BundleLine{
			Armenian: w.Armenian,
			Russian:  w.Russian,
			Source:   w.Source,
			Words:    make([]BundleWord, 0, len(items)),
		}
		for _, item := range items {
			bLine.Words = append(bLine.Words, BundleWord{
				Lemma:       item.Lemma,
				Translation: item.Translation,
				Type:        item.WordType,
				SurfaceForm: item.SurfaceForm,
				Note:        item.Note,
			})
		}
		bundle.Lines = append(bundle.Lines, bLine)
	}

	return bundle, nil
}

// SaveSentPoll records which dictionary line a sent Telegram poll message belongs to.
func SaveSentPoll(db *sql.DB, chatID int64, messageID int, lineID int64) error {
	_, err := db.Exec(`
		INSERT INTO sent_polls (chat_id, message_id, line_id)
		VALUES (?, ?, ?)
		ON CONFLICT(chat_id, message_id) DO UPDATE SET line_id = excluded.line_id;`,
		chatID, messageID, lineID,
	)
	return err
}

// GetLineBySentPoll looks up the sentence line associated with a Telegram poll message.
func GetLineBySentPoll(db *sql.DB, chatID int64, messageID int) (*Word, error) {
	query := `
		SELECT w.id, w.armenian, w.russian, COALESCE(w.source, '')
		FROM sent_polls sp
		JOIN words w ON w.id = sp.line_id
		WHERE sp.chat_id = ? AND sp.message_id = ?`
	var w Word
	err := db.QueryRow(query, chatID, messageID).Scan(&w.ID, &w.Armenian, &w.Russian, &w.Source)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// GetLineByArmenian looks up a sentence line by its exact Armenian text.
func GetLineByArmenian(db *sql.DB, armenian string) (*Word, error) {
	query := `SELECT id, armenian, russian, COALESCE(source, '') FROM words WHERE armenian = ?`
	var w Word
	err := db.QueryRow(query, armenian).Scan(&w.ID, &w.Armenian, &w.Russian, &w.Source)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// GetLineVocab returns all vocabulary items linked to a sentence line, in order.
func GetLineVocab(db *sql.DB, lineID int64) ([]LineVocabItem, error) {
	query := `
		SELECT v.id, v.lemma, v.translation, v.word_type, lv.surface_form, lv.note, lv.position
		FROM line_vocab lv
		JOIN vocab_words v ON v.id = lv.vocab_id
		WHERE lv.line_id = ?
		ORDER BY lv.position ASC, lv.id ASC`
	rows, err := db.Query(query, lineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []LineVocabItem
	for rows.Next() {
		var item LineVocabItem
		if err := rows.Scan(&item.VocabID, &item.Lemma, &item.Translation, &item.WordType, &item.SurfaceForm, &item.Note, &item.Position); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// GetTotalVocabCount returns the total number of distinct vocabulary words in vocab_words.
func GetTotalVocabCount(db *sql.DB) (int, error) {
	var count int
	err := db.QueryRow(`SELECT COUNT(*) FROM vocab_words`).Scan(&count)
	return count, err
}

// GetVocabDistractors returns up to count incorrect Russian translations from vocab_words
// across all stories/sets, prioritizing words with the same word_type first and falling back
// to any word_type if fewer than count matching-type distractors exist.
func GetVocabDistractors(db *sql.DB, correctTranslation, wordType string, count int) ([]string, error) {
	if count <= 0 {
		return nil, nil
	}

	var options []string
	seen := map[string]bool{correctTranslation: true}

	// 1. Prefer distractors of the same word_type (from any story/set).
	if wordType != "" {
		rows, err := db.Query(`
			SELECT DISTINCT translation
			FROM vocab_words
			WHERE translation != ? AND word_type = ?
			ORDER BY RANDOM()
			LIMIT ?`, correctTranslation, wordType, count)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var opt string
			if err := rows.Scan(&opt); err != nil {
				rows.Close()
				return nil, err
			}
			if !seen[opt] {
				seen[opt] = true
				options = append(options, opt)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	// 2. Fallback to any other word_type if needed.
	if len(options) < count {
		remaining := count - len(options)
		rows, err := db.Query(`
			SELECT DISTINCT translation
			FROM vocab_words
			WHERE translation != ?
			ORDER BY RANDOM()
			LIMIT ?`, correctTranslation, remaining+len(options))
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		for rows.Next() && len(options) < count {
			var opt string
			if err := rows.Scan(&opt); err != nil {
				return nil, err
			}
			if !seen[opt] {
				seen[opt] = true
				options = append(options, opt)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	return options, nil
}
