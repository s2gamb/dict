package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

func TestStoryModeAndChapterProgression(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Insert a 23-line story (3 chapters: 10, 10, 3)
	for i := 1; i <= 23; i++ {
		if err := InsertWord(db, fmt.Sprintf("hy-%02d", i), fmt.Sprintf("ru-%02d", i), "long_story"); err != nil {
			t.Fatalf("InsertWord %d failed: %v", i, err)
		}
	}

	const userID int64 = 12345
	if err := RegisterUser(db, userID, "tester", "Test"); err != nil {
		t.Fatalf("RegisterUser failed: %v", err)
	}

	// Default mode should be story, cursor 0
	mode, cursor, err := GetUserQuizSettings(db, userID)
	if err != nil {
		t.Fatalf("GetUserQuizSettings failed: %v", err)
	}
	if mode != QuizModeStory || cursor != 0 {
		t.Fatalf("expected default (story, 0), got (%q, %d)", mode, cursor)
	}

	// Switch to random and back to story
	if err := SetUserQuizMode(db, userID, QuizModeRandom); err != nil {
		t.Fatalf("SetUserQuizMode failed: %v", err)
	}
	mode, _, err = GetUserQuizSettings(db, userID)
	if err != nil || mode != QuizModeRandom {
		t.Fatalf("expected mode random, got %q (err=%v)", mode, err)
	}
	if err := SetUserQuizMode(db, userID, QuizModeStory); err != nil {
		t.Fatalf("SetUserQuizMode failed: %v", err)
	}

	// Chapter 1: words 1..10 in sequence
	ch1, err := GetSequentialWords(db, cursor, ChapterSize)
	if err != nil {
		t.Fatalf("GetSequentialWords ch1 failed: %v", err)
	}
	if len(ch1) != 10 || ch1[0].Armenian != "hy-01" || ch1[9].Armenian != "hy-10" {
		t.Fatalf("unexpected chapter 1 words: len=%d first=%v last=%v", len(ch1), ch1[0], ch1[len(ch1)-1])
	}
	chNum, _ := GetStoryChapterNumber(db, cursor, ChapterSize)
	if chNum != 1 {
		t.Fatalf("expected chapter 1, got %d", chNum)
	}

	// Fail Chapter 1 (6/10 < 70%) -> cursor should stay 0
	passed, completed, err := advanceStoryProgress(db, userID, ch1, 6)
	if err != nil || passed || completed {
		t.Fatalf("expected fail on 6/10, got passed=%v completed=%v err=%v", passed, completed, err)
	}
	_, cursor, _ = GetUserQuizSettings(db, userID)
	if cursor != 0 {
		t.Fatalf("expected cursor to remain 0 after failed chapter, got %d", cursor)
	}

	// Pass Chapter 1 (7/10 == 70%) -> cursor should advance to word 10
	passed, completed, err = advanceStoryProgress(db, userID, ch1, 7)
	if err != nil || !passed || completed {
		t.Fatalf("expected pass (not story end) on 7/10, got passed=%v completed=%v err=%v", passed, completed, err)
	}
	_, cursor, _ = GetUserQuizSettings(db, userID)
	if cursor != ch1[9].ID {
		t.Fatalf("expected cursor=%d, got %d", ch1[9].ID, cursor)
	}

	// Chapter 2: words 11..20 in sequence
	ch2, err := GetSequentialWords(db, cursor, ChapterSize)
	if err != nil {
		t.Fatalf("GetSequentialWords ch2 failed: %v", err)
	}
	if len(ch2) != 10 || ch2[0].Armenian != "hy-11" || ch2[9].Armenian != "hy-20" {
		t.Fatalf("unexpected chapter 2 words: len=%d first=%v last=%v", len(ch2), ch2[0], ch2[len(ch2)-1])
	}
	chNum, _ = GetStoryChapterNumber(db, cursor, ChapterSize)
	if chNum != 2 {
		t.Fatalf("expected chapter 2, got %d", chNum)
	}

	// Pass Chapter 2 (8/10) -> advance to word 20
	passed, completed, err = advanceStoryProgress(db, userID, ch2, 8)
	if err != nil || !passed || completed {
		t.Fatalf("expected pass on ch2, got passed=%v completed=%v err=%v", passed, completed, err)
	}
	_, cursor, _ = GetUserQuizSettings(db, userID)

	// Chapter 3: words 21..23
	ch3, err := GetSequentialWords(db, cursor, ChapterSize)
	if err != nil {
		t.Fatalf("GetSequentialWords ch3 failed: %v", err)
	}
	if len(ch3) != 3 || ch3[0].Armenian != "hy-21" || ch3[2].Armenian != "hy-23" {
		t.Fatalf("unexpected chapter 3 words: len=%d", len(ch3))
	}
	chNum, _ = GetStoryChapterNumber(db, cursor, ChapterSize)
	if chNum != 3 {
		t.Fatalf("expected chapter 3, got %d", chNum)
	}

	// Pass Chapter 3 (3/3) -> completes story and resets cursor to 0
	passed, completed, err = advanceStoryProgress(db, userID, ch3, 3)
	if err != nil || !passed || !completed {
		t.Fatalf("expected story completion on ch3, got passed=%v completed=%v err=%v", passed, completed, err)
	}
	_, cursor, _ = GetUserQuizSettings(db, userID)
	if cursor != 0 {
		t.Fatalf("expected cursor reset to 0 after story completion, got %d", cursor)
	}
}

func TestLegacyUsersTableMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	// Create a legacy users table without quiz_mode and story_cursor
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	_, err = rawDB.Exec(`CREATE TABLE users (
		telegram_id INTEGER PRIMARY KEY,
		username TEXT,
		first_name TEXT,
		registered_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		last_active_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO users (telegram_id, username, first_name) VALUES (999, 'legacy', 'Legacy');`)
	if err != nil {
		t.Fatalf("legacy setup failed: %v", err)
	}
	rawDB.Close()

	// InitDB should migrate cleanly
	db, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB migration failed: %v", err)
	}
	defer db.Close()

	mode, cursor, err := GetUserQuizSettings(db, 999)
	if err != nil {
		t.Fatalf("GetUserQuizSettings after migration failed: %v", err)
	}
	if mode != QuizModeStory || cursor != 0 {
		t.Fatalf("expected migrated defaults (story, 0), got (%q, %d)", mode, cursor)
	}
}
