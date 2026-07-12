package main

import (
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type QuizState struct {
	SeriesID      int64
	ChatID        int64
	Words         []Word
	CurrentIndex  int
	CorrectCount  int
	CurrentPollID string
	CorrectOption int
}

var (
	activeQuizzes       = make(map[string]*QuizState)
	activeQuizzesByChat = make(map[int64]*QuizState)
	quizMutex           sync.Mutex
)

// StartBot initializes and runs the Telegram Bot update loop.
func StartBot(token string, db *sql.DB) error {
	bot, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		return fmt.Errorf("failed to create bot: %w", err)
	}

	bot.Debug = false
	log.Printf("Authorized on account %s", bot.Self.UserName)

	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60

	updates := bot.GetUpdatesChan(u)

	// Start the scheduler in the background
	go StartScheduler(bot, db)

	for update := range updates {
		if update.Message != nil {
			handleMessage(bot, db, update.Message)
		} else if update.PollAnswer != nil {
			handlePollAnswer(bot, db, update.PollAnswer)
		}
	}

	return nil
}

func handleMessage(bot *tgbotapi.BotAPI, db *sql.DB, msg *tgbotapi.Message) {
	if !msg.IsCommand() {
		return
	}

	chatID := msg.Chat.ID
	username := msg.From.UserName
	firstName := msg.From.FirstName

	// Register user
	if err := RegisterUser(db, chatID, username, firstName); err != nil {
		log.Printf("Error registering user %d: %v", chatID, err)
	}

	switch msg.Command() {
	case "start":
		welcomeText := fmt.Sprintf("Welcome, %s! 🇦🇲\n\nI am your Armenian learning assistant. Here is what you can do:\n"+
			"- Send /quiz to start a new 10-word quiz series\n"+
			"- Send /stats to view your progress\n"+
			"- Send /help to list all commands\n\n"+
			"To upload new words, use the CLI tool on the host machine.", firstName)
		sendTextMessage(bot, chatID, welcomeText)

	case "help":
		helpText := "Available commands:\n" +
			"/quiz - Start a new 10-question Armenian-to-Russian native quiz series\n" +
			"/stats - View your quiz statistics (completed series, weekly progress, and best score)\n" +
			"/help - Display this help message"
		sendTextMessage(bot, chatID, helpText)

	case "quiz":
		startQuizSeriesFlow(bot, db, chatID, false)

	case "stats":
		showStats(bot, db, chatID)

	default:
		sendTextMessage(bot, chatID, "Unknown command. Send /help for available commands.")
	}
}

func startQuizSeriesFlow(bot *tgbotapi.BotAPI, db *sql.DB, chatID int64, isRandomTrigger bool) {
	// 1. Get random words (10)
	words, err := GetRandomWords(db, 10)
	if err != nil {
		log.Printf("Error fetching words: %v", err)
		sendTextMessage(bot, chatID, "An error occurred while preparing the quiz. Please try again.")
		return
	}

	if len(words) < 2 {
		sendTextMessage(bot, chatID, "The dictionary doesn't have enough words. You need at least 2 words to play. Please upload words using the CLI first!")
		return
	}

	// Lock mutex to update active quiz state
	quizMutex.Lock()
	if oldState, exists := activeQuizzesByChat[chatID]; exists {
		// Clean up old active quiz state
		delete(activeQuizzes, oldState.CurrentPollID)
		CompleteQuizSeries(db, oldState.SeriesID, oldState.CorrectCount)
	}

	seriesID, err := StartQuizSeries(db, chatID, len(words), isRandomTrigger)
	if err != nil {
		quizMutex.Unlock()
		log.Printf("Error starting quiz series in DB: %v", err)
		sendTextMessage(bot, chatID, "An error occurred while starting the quiz series. Please try again.")
		return
	}

	state := &QuizState{
		SeriesID:     seriesID,
		ChatID:       chatID,
		Words:        words,
		CurrentIndex: 0,
		CorrectCount: 0,
	}

	activeQuizzesByChat[chatID] = state
	quizMutex.Unlock()

	if isRandomTrigger {
		sendTextMessage(bot, chatID, "🔔 Time for a random weekly quiz! Here is your first question:")
	} else {
		sendTextMessage(bot, chatID, fmt.Sprintf("Starting a new quiz series with %d words! Good luck! 👍", len(words)))
	}

	sendNextQuestion(bot, db, state)
}

func sendNextQuestion(bot *tgbotapi.BotAPI, db *sql.DB, state *QuizState) {
	word := state.Words[state.CurrentIndex]

	// Get distractors
	incorrects, err := GetIncorrectOptions(db, word.Russian, 3)
	if err != nil {
		log.Printf("Error getting incorrect options: %v", err)
		sendTextMessage(bot, state.ChatID, "An error occurred while loading the quiz question. Retrying...")
		return
	}

	// Build options (correct one + incorrects)
	options := append([]string{word.Russian}, incorrects...)

	// Shuffle options
	shuffled := make([]string, len(options))
	perm := rand.Perm(len(options))
	correctOptionIndex := 0
	for i, v := range perm {
		shuffled[v] = options[i]
		if i == 0 {
			correctOptionIndex = v
		}
	}

	pollConfig := tgbotapi.SendPollConfig{
		BaseChat: tgbotapi.BaseChat{
			ChatID: state.ChatID,
		},
		Type:            "quiz",
		Question:        fmt.Sprintf("Translate: %s", word.Armenian),
		Options:         shuffled,
		CorrectOptionID: int64(correctOptionIndex),
		IsAnonymous:     false,
	}
	if word.Source != "" {
		pollConfig.Explanation = fmt.Sprintf("Source: %s", word.Source)
	}

	msg, err := bot.Send(pollConfig)
	if err != nil {
		log.Printf("Error sending poll: %v", err)
		sendTextMessage(bot, state.ChatID, "Failed to send the quiz question. Please try /quiz again.")
		return
	}

	if msg.Poll == nil {
		log.Printf("Error: Message returned from SendPoll has no Poll field")
		sendTextMessage(bot, state.ChatID, "Failed to initialize quiz question. Please try /quiz again.")
		return
	}

	quizMutex.Lock()
	// Remove old poll mapping if exists
	if state.CurrentPollID != "" {
		delete(activeQuizzes, state.CurrentPollID)
	}
	state.CurrentPollID = msg.Poll.ID
	state.CorrectOption = correctOptionIndex
	activeQuizzes[msg.Poll.ID] = state
	quizMutex.Unlock()
}

func handlePollAnswer(bot *tgbotapi.BotAPI, db *sql.DB, answer *tgbotapi.PollAnswer) {
	quizMutex.Lock()
	state, exists := activeQuizzes[answer.PollID]
	if !exists {
		quizMutex.Unlock()
		return // Poll answer not for our active quizzes
	}
	quizMutex.Unlock()

	// Check answer
	if len(answer.OptionIDs) > 0 && int(answer.OptionIDs[0]) == state.CorrectOption {
		state.CorrectCount++
	}

	state.CurrentIndex++

	if state.CurrentIndex < len(state.Words) {
		sendNextQuestion(bot, db, state)
	} else {
		// Series completed!
		quizMutex.Lock()
		delete(activeQuizzes, answer.PollID)
		delete(activeQuizzesByChat, state.ChatID)
		quizMutex.Unlock()

		if err := CompleteQuizSeries(db, state.SeriesID, state.CorrectCount); err != nil {
			log.Printf("Error completing quiz series in DB: %v", err)
		}

		completionMsg := fmt.Sprintf("🎉 Quiz series completed!\n\nScore: %d/%d correct.", state.CorrectCount, len(state.Words))
		if state.CorrectCount == len(state.Words) {
			completionMsg += "\nExcellent work! Perfect score! 🌟"
		} else if state.CorrectCount >= len(state.Words)/2 {
			completionMsg += "\nGood job! Keep it up! 💪"
		} else {
			completionMsg += "\nKeep practicing, you will get better! 📚"
		}
		sendTextMessage(bot, state.ChatID, completionMsg)
	}
}

func showStats(bot *tgbotapi.BotAPI, db *sql.DB, chatID int64) {
	// Calculate current week start (Monday)
	now := time.Now()
	// Roll back to Monday 00:00:00
	offset := int(now.Weekday()) - 1
	if offset < 0 {
		offset = 6 // Sunday
	}
	startOfWeek := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -offset)

	weeklyCount, weeklyBest, err := GetWeeklyUserStats(db, chatID, startOfWeek)
	if err != nil {
		log.Printf("Error getting weekly stats: %v", err)
		sendTextMessage(bot, chatID, "Error loading statistics.")
		return
	}

	lifetimeCount, err := GetLifetimeUserStats(db, chatID)
	if err != nil {
		log.Printf("Error getting lifetime stats: %v", err)
		sendTextMessage(bot, chatID, "Error loading statistics.")
		return
	}

	statsMsg := fmt.Sprintf("📊 *Your Progress Statistics*\n\n"+
		"*This Week (since Monday):*\n"+
		"• Quiz Series Completed: %d\n"+
		"• Best Score: %d/10\n\n"+
		"*Lifetime:*\n"+
		"• Total Series Completed: %d\n\n"+
		"Keep studying to hit your weekly goals! 🚀",
		weeklyCount, weeklyBest, lifetimeCount)

	msg := tgbotapi.NewMessage(chatID, statsMsg)
	msg.ParseMode = "markdown"
	if _, err := bot.Send(msg); err != nil {
		log.Printf("Error sending stats message: %v", err)
	}
}

func sendTextMessage(bot *tgbotapi.BotAPI, chatID int64, text string) {
	msg := tgbotapi.NewMessage(chatID, text)
	if _, err := bot.Send(msg); err != nil {
		log.Printf("Error sending message to %d: %v", chatID, err)
	}
}
