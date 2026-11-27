package main

import (
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// StartScheduler starts the background scheduler loop.
func StartScheduler(bot *tgbotapi.BotAPI, db *sql.DB) {
	log.Println("Background scheduler started")
	// Run check immediately on start, then check every 15 minutes.
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()

	// Initial check on startup
	runChecks(bot, db)

	for range ticker.C {
		runChecks(bot, db)
	}
}

func runChecks(bot *tgbotapi.BotAPI, db *sql.DB) {
	now := time.Now()
	year, week := now.ISOWeek()
	weekStartStr := fmt.Sprintf("%d-W%02d", year, week)

	users, err := GetUsers(db)
	if err != nil {
		log.Printf("Scheduler error fetching users: %v", err)
		return
	}

	for _, user := range users {
		// 1. Check Weekly Summary Stats
		// Trigger time: Sunday between 20:00 and 21:00 (8:00 PM to 9:00 PM local time)
		if now.Weekday() == time.Sunday && now.Hour() >= 20 && now.Hour() < 21 {
			sendWeeklyStatsNotification(bot, db, user, weekStartStr, now)
		}

		// 2. Check Random Weekly Quiz
		checkAndTriggerRandomQuiz(bot, db, user, weekStartStr, now)
	}
}

func sendWeeklyStatsNotification(bot *tgbotapi.BotAPI, db *sql.DB, user User, weekStartStr string, now time.Time) {
	// Attempt to log the event in scheduler_log. If it's already logged, returns false.
	logged, err := LogSchedulerEvent(db, "weekly_stats", user.TelegramID, weekStartStr)
	if err != nil {
		log.Printf("Scheduler error logging weekly stats for user %d: %v", user.TelegramID, err)
		return
	}
	if !logged {
		return // Already sent for this week
	}

	// Calculate start of this week (Monday)
	offset := int(now.Weekday()) - 1
	if offset < 0 {
		offset = 6 // Sunday
	}
	startOfWeek := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -offset)

	seriesCount, bestScore, err := GetWeeklyUserStats(db, user.TelegramID, startOfWeek)
	if err != nil {
		log.Printf("Scheduler error loading weekly stats for user %d: %v", user.TelegramID, err)
		return
	}

	summaryMsg := fmt.Sprintf("📊 *Weekly Progress Report* 🇦🇲\n\n"+
		"Hey %s! Here is your learning summary for this week:\n"+
		"• Quiz Series Completed: *%d*\n"+
		"• Best Quiz Score: *%d/10*\n\n",
		user.FirstName, seriesCount, bestScore)

	if seriesCount == 0 {
		summaryMsg += "You didn't complete any quiz series this week. Let's try to complete at least one next week! 📚"
	} else if seriesCount < 3 {
		summaryMsg += "Good start! Try doing a few more quizzes next week to speed up your learning. 💪"
	} else {
		summaryMsg += "Awesome job! You are making great progress! 🌟"
	}

	msg := tgbotapi.NewMessage(user.TelegramID, summaryMsg)
	msg.ParseMode = "markdown"
	if _, err := bot.Send(msg); err != nil {
		log.Printf("Scheduler error sending weekly report to %d: %v", user.TelegramID, err)
	}
}

func checkAndTriggerRandomQuiz(bot *tgbotapi.BotAPI, db *sql.DB, user User, weekStartStr string, now time.Time) {
	// Query current scheduled state for this user
	storedWeekStart, day, hour, triggered, err := GetSchedulerState(db, user.TelegramID)
	if err != nil && err != sql.ErrNoRows {
		log.Printf("Scheduler error fetching scheduled state for user %d: %v", user.TelegramID, err)
		return
	}

	// If no state exists or it is from a previous week, schedule a new random quiz
	if err == sql.ErrNoRows || storedWeekStart != weekStartStr {
		// Generate random day (Monday = 1, to Saturday = 6)
		randDay := rand.Intn(6) + 1
		// Generate random hour (9:00 AM to 20:00 PM)
		randHour := rand.Intn(12) + 9

		if err := SaveSchedulerState(db, user.TelegramID, weekStartStr, randDay, randHour); err != nil {
			log.Printf("Scheduler error saving schedule for user %d: %v", user.TelegramID, err)
			return
		}
		log.Printf("Scheduled random quiz for user %d on day %d at %d:00 (Week %s)", user.TelegramID, randDay, randHour, weekStartStr)
		return
	}

	// If already triggered this week, nothing to do
	if triggered {
		return
	}

	// Check if it's time to trigger
	currentDayNum := int(now.Weekday())
	if currentDayNum == 0 {
		currentDayNum = 7 // Map Sunday to 7
	}

	// We only trigger if:
	// 1. Current day is >= scheduled day
	// 2. Current hour is >= scheduled hour
	if currentDayNum > day || (currentDayNum == day && now.Hour() >= hour) {
		// Attempt to log the event in scheduler_log to prevent double trigger
		logged, err := LogSchedulerEvent(db, "random_quiz", user.TelegramID, weekStartStr)
		if err != nil {
			log.Printf("Scheduler error logging random quiz event for user %d: %v", user.TelegramID, err)
			return
		}
		if !logged {
			// Already triggered (maybe logged, but scheduler_state triggered flag wasn't updated yet)
			// Update the scheduler_state flag to be consistent
			_ = MarkSchedulerStateTriggered(db, user.TelegramID)
			return
		}

		// Mark as triggered in state
		if err := MarkSchedulerStateTriggered(db, user.TelegramID); err != nil {
			log.Printf("Scheduler error marking state triggered for user %d: %v", user.TelegramID, err)
		}

		// Initiate quiz in default (story) mode!
		log.Printf("Triggering weekly quiz in default mode (%s) for user %d", DefaultQuizMode, user.TelegramID)
		startQuizSeriesFlow(bot, db, user.TelegramID, true, DefaultQuizMode)
	}
}
