package main

import (
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

type QuizState struct {
	SeriesID         int64
	ChatID           int64
	Mode             string
	ChapterNum       int
	Words            []Word
	CurrentIndex     int
	CorrectCount     int
	CurrentPollID    string
	CurrentMessageID int
	CorrectOption    int
}

type TrainsetState struct {
	ChatID        int64
	Line          Word
	Items         []LineVocabItem
	CurrentIndex  int
	CorrectCount  int
	CurrentPollID string
	CorrectOption int
}

var (
	activeQuizzes         = make(map[string]*QuizState)
	activeQuizzesByChat   = make(map[int64]*QuizState)
	activeTrainsets       = make(map[string]*TrainsetState)
	activeTrainsetsByChat = make(map[int64]*TrainsetState)
	quizMutex             sync.Mutex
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
			"- Send /quiz to start a quiz (default: sequential story mode)\n"+
			"- Reply to any quiz poll with /trainset to practice individual words from that line\n"+
			"- Send /mode to switch between story (sequential) and random mode\n"+
			"- Send /stats to view your progress\n"+
			"- Send /help to list all commands\n\n"+
			"To upload new words, use the CLI tool on the host machine.", firstName)
		sendTextMessage(bot, chatID, welcomeText)

	case "help":
		helpText := "Available commands:\n" +
			"/quiz [story|random] - Start a quiz series in your current mode (or override for one quiz)\n" +
			"/trainset (reply to a quiz poll) - Start a side quiz with the vocabulary words from that line\n" +
			"/mode [story|random] - Switch between sequential story mode (default) and random mode\n" +
			"/stats - View your quiz statistics (completed series, weekly progress, and best score)\n" +
			"/help - Display this help message"
		sendTextMessage(bot, chatID, helpText)

	case "mode":
		handleModeCommand(bot, db, chatID, strings.TrimSpace(msg.CommandArguments()))

	case "trainset":
		handleTrainsetCommand(bot, db, msg)

	case "quiz":
		modeArg := strings.ToLower(strings.TrimSpace(msg.CommandArguments()))
		mode := ""
		switch modeArg {
		case "":
			var err error
			mode, _, err = GetUserQuizSettings(db, chatID)
			if err != nil {
				log.Printf("Error fetching quiz settings for user %d: %v", chatID, err)
				mode = DefaultQuizMode
			}
		case QuizModeStory, QuizModeRandom:
			mode = modeArg
		default:
			sendTextMessage(bot, chatID, "Unknown quiz mode. Use /quiz, /quiz story, or /quiz random.")
			return
		}
		startQuizSeriesFlow(bot, db, chatID, false, mode)

	case "stats":
		showStats(bot, db, chatID)

	default:
		sendTextMessage(bot, chatID, "Unknown command. Send /help for available commands.")
	}
}

func handleModeCommand(bot *tgbotapi.BotAPI, db *sql.DB, chatID int64, arg string) {
	currentMode, _, err := GetUserQuizSettings(db, chatID)
	if err != nil {
		log.Printf("Error loading mode for user %d: %v", chatID, err)
		sendTextMessage(bot, chatID, "Error loading your quiz mode. Please try again.")
		return
	}

	var newMode string
	switch strings.ToLower(arg) {
	case "":
		if currentMode == QuizModeStory {
			newMode = QuizModeRandom
		} else {
			newMode = QuizModeStory
		}
	case QuizModeStory, "sequential":
		newMode = QuizModeStory
	case QuizModeRandom:
		newMode = QuizModeRandom
	default:
		sendTextMessage(bot, chatID, fmt.Sprintf("Current mode: %s.\nUsage: /mode story | /mode random (or /mode to toggle).", currentMode))
		return
	}

	if err := SetUserQuizMode(db, chatID, newMode); err != nil {
		log.Printf("Error saving mode for user %d: %v", chatID, err)
		sendTextMessage(bot, chatID, "Error updating quiz mode. Please try again.")
		return
	}

	if newMode == QuizModeStory {
		sendTextMessage(bot, chatID, fmt.Sprintf("📖 Quiz mode set to story (sequential chapters). Pass a chapter with %d%%+ to unlock the next one!", int(StoryPassThreshold*100)))
	} else {
		sendTextMessage(bot, chatID, fmt.Sprintf("🎲 Quiz mode set to random (%d random words per quiz).", ChapterSize))
	}
}

func startQuizSeriesFlow(bot *tgbotapi.BotAPI, db *sql.DB, chatID int64, isScheduledTrigger bool, mode string) {
	if mode != QuizModeStory && mode != QuizModeRandom {
		mode = DefaultQuizMode
	}

	totalWords, err := GetTotalWordsCount(db)
	if err != nil {
		log.Printf("Error counting words: %v", err)
		sendTextMessage(bot, chatID, "An error occurred while preparing the quiz. Please try again.")
		return
	}
	if totalWords < 2 {
		sendTextMessage(bot, chatID, "The dictionary doesn't have enough words. You need at least 2 words to play. Please upload words using the CLI first!")
		return
	}

	var words []Word
	chapterNum := 1

	if mode == QuizModeStory {
		_, cursor, err := GetUserQuizSettings(db, chatID)
		if err != nil {
			log.Printf("Error fetching story cursor for user %d: %v", chatID, err)
			cursor = 0
		}

		words, err = GetSequentialWords(db, cursor, ChapterSize)
		if err != nil {
			log.Printf("Error fetching sequential words: %v", err)
			sendTextMessage(bot, chatID, "An error occurred while preparing the quiz. Please try again.")
			return
		}
		if len(words) == 0 && cursor > 0 {
			// Wrap around if the cursor was at or past the end
			cursor = 0
			_ = SetUserStoryCursor(db, chatID, 0)
			words, err = GetSequentialWords(db, 0, ChapterSize)
			if err != nil {
				log.Printf("Error fetching sequential words after wrap: %v", err)
				sendTextMessage(bot, chatID, "An error occurred while preparing the quiz. Please try again.")
				return
			}
		}

		chapterNum, err = GetStoryChapterNumber(db, cursor, ChapterSize)
		if err != nil {
			log.Printf("Error computing chapter number: %v", err)
			chapterNum = 1
		}
	} else {
		words, err = GetRandomWords(db, ChapterSize)
		if err != nil {
			log.Printf("Error fetching words: %v", err)
			sendTextMessage(bot, chatID, "An error occurred while preparing the quiz. Please try again.")
			return
		}
	}

	if len(words) == 0 {
		sendTextMessage(bot, chatID, "The dictionary doesn't have enough words. Please upload words using the CLI first!")
		return
	}

	// Lock mutex to update active quiz state
	quizMutex.Lock()
	if oldState, exists := activeQuizzesByChat[chatID]; exists {
		// Clean up old active quiz state
		delete(activeQuizzes, oldState.CurrentPollID)
		CompleteQuizSeries(db, oldState.SeriesID, oldState.CorrectCount)
	}

	seriesID, err := StartQuizSeries(db, chatID, len(words), isScheduledTrigger)
	if err != nil {
		quizMutex.Unlock()
		log.Printf("Error starting quiz series in DB: %v", err)
		sendTextMessage(bot, chatID, "An error occurred while starting the quiz series. Please try again.")
		return
	}

	state := &QuizState{
		SeriesID:     seriesID,
		ChatID:       chatID,
		Mode:         mode,
		ChapterNum:   chapterNum,
		Words:        words,
		CurrentIndex: 0,
		CorrectCount: 0,
	}

	activeQuizzesByChat[chatID] = state
	quizMutex.Unlock()

	if isScheduledTrigger {
		if mode == QuizModeStory {
			sendTextMessage(bot, chatID, fmt.Sprintf("🔔 Time for your weekly quiz! Starting Chapter %d (%d questions):", chapterNum, len(words)))
		} else {
			sendTextMessage(bot, chatID, "🔔 Time for your weekly quiz! Here is your first question:")
		}
	} else if mode == QuizModeStory {
		sendTextMessage(bot, chatID, fmt.Sprintf("📖 Starting Story Mode — Chapter %d (%d questions)! Score at least %d%% to unlock the next chapter.", chapterNum, len(words), int(StoryPassThreshold*100)))
	} else {
		sendTextMessage(bot, chatID, fmt.Sprintf("🎲 Starting Random Mode quiz with %d words! Good luck! 👍", len(words)))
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

	if err := SaveSentPoll(db, state.ChatID, msg.MessageID, word.ID); err != nil {
		log.Printf("Error saving sent poll mapping (chat=%d, msg=%d, line=%d): %v", state.ChatID, msg.MessageID, word.ID, err)
	}

	quizMutex.Lock()
	// Remove old poll mapping if exists
	if state.CurrentPollID != "" {
		delete(activeQuizzes, state.CurrentPollID)
	}
	state.CurrentPollID = msg.Poll.ID
	state.CurrentMessageID = msg.MessageID
	state.CorrectOption = correctOptionIndex
	activeQuizzes[msg.Poll.ID] = state
	quizMutex.Unlock()
}

func handleTrainsetCommand(bot *tgbotapi.BotAPI, db *sql.DB, msg *tgbotapi.Message) {
	chatID := msg.Chat.ID
	if msg.ReplyToMessage == nil {
		sendTextMessage(bot, chatID, "Reply to any quiz poll with /trainset to practice the words from that line.")
		return
	}

	line, err := resolveLineFromReply(db, chatID, msg.ReplyToMessage)
	if err != nil {
		log.Printf("Error resolving line for /trainset in chat %d: %v", chatID, err)
		sendTextMessage(bot, chatID, "An error occurred while looking up that quiz line. Please try again.")
		return
	}
	if line == nil {
		sendTextMessage(bot, chatID, "I couldn't match that message to a quiz line. Please reply directly to a sentence quiz poll with /trainset.")
		return
	}

	items, err := GetLineVocab(db, line.ID)
	if err != nil {
		log.Printf("Error loading vocab for line %d: %v", line.ID, err)
		sendTextMessage(bot, chatID, "An error occurred while loading vocabulary for this line.")
		return
	}
	if len(items) == 0 {
		sendTextMessage(bot, chatID, "This line doesn't have any extracted vocabulary words yet. Extract and import a bundle for it first!")
		return
	}

	totalVocab, err := GetTotalVocabCount(db)
	if err != nil {
		log.Printf("Error counting vocab words: %v", err)
		sendTextMessage(bot, chatID, "An error occurred while preparing the trainset.")
		return
	}
	if totalVocab < 2 {
		sendTextMessage(bot, chatID, "Not enough vocabulary words in the dictionary to build quiz options (need at least 2).")
		return
	}

	quizMutex.Lock()
	if oldTrainset, exists := activeTrainsetsByChat[chatID]; exists {
		delete(activeTrainsets, oldTrainset.CurrentPollID)
	}
	tState := &TrainsetState{
		ChatID:       chatID,
		Line:         *line,
		Items:        items,
		CurrentIndex: 0,
		CorrectCount: 0,
	}
	activeTrainsetsByChat[chatID] = tState
	quizMutex.Unlock()

	sendTextMessage(bot, chatID, fmt.Sprintf("🧩 Starting word trainset (%d words from this line):", len(items)))
	sendNextTrainsetQuestion(bot, db, tState)
}

func resolveLineFromReply(db *sql.DB, chatID int64, replyMsg *tgbotapi.Message) (*Word, error) {
	if replyMsg == nil {
		return nil, nil
	}

	line, err := GetLineBySentPoll(db, chatID, replyMsg.MessageID)
	if err != nil {
		return nil, err
	}
	if line != nil {
		return line, nil
	}

	// Fallback for polls sent before sent_polls tracking was added.
	if replyMsg.Poll != nil && strings.HasPrefix(replyMsg.Poll.Question, "Translate: ") {
		armenian := strings.TrimSpace(strings.TrimPrefix(replyMsg.Poll.Question, "Translate: "))
		if armenian != "" {
			return GetLineByArmenian(db, armenian)
		}
	}

	return nil, nil
}

func formatTrainsetQuestion(item LineVocabItem) string {
	wordType := item.WordType
	if wordType == "" {
		wordType = "other"
	}
	var q string
	if item.SurfaceForm != "" && !strings.EqualFold(item.SurfaceForm, item.Lemma) {
		q = fmt.Sprintf("Translate (%s): %s [in line: %s]", wordType, item.Lemma, item.SurfaceForm)
	} else {
		q = fmt.Sprintf("Translate (%s): %s", wordType, item.Lemma)
	}
	return truncateRunes(q, 300)
}

func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func sendNextTrainsetQuestion(bot *tgbotapi.BotAPI, db *sql.DB, state *TrainsetState) {
	item := state.Items[state.CurrentIndex]

	distractors, err := GetVocabDistractors(db, item.Translation, item.WordType, 3)
	if err != nil {
		log.Printf("Error getting vocab distractors: %v", err)
		sendTextMessage(bot, state.ChatID, "An error occurred while loading the trainset question.")
		return
	}

	options := append([]string{item.Translation}, distractors...)
	if len(options) < 2 {
		sendTextMessage(bot, state.ChatID, "Not enough distinct vocabulary translations to generate quiz options.")
		return
	}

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
		Question:        formatTrainsetQuestion(item),
		Options:         shuffled,
		CorrectOptionID: int64(correctOptionIndex),
		IsAnonymous:     false,
	}
	if item.Note != "" {
		pollConfig.Explanation = truncateRunes(item.Note, 200)
	}

	msg, err := bot.Send(pollConfig)
	if err != nil {
		log.Printf("Error sending trainset poll: %v", err)
		sendTextMessage(bot, state.ChatID, "Failed to send the trainset question. Please try /trainset again.")
		return
	}
	if msg.Poll == nil {
		log.Printf("Error: Message returned from SendPoll (trainset) has no Poll field")
		sendTextMessage(bot, state.ChatID, "Failed to initialize trainset question. Please try /trainset again.")
		return
	}

	quizMutex.Lock()
	if state.CurrentPollID != "" {
		delete(activeTrainsets, state.CurrentPollID)
	}
	state.CurrentPollID = msg.Poll.ID
	state.CorrectOption = correctOptionIndex
	activeTrainsets[msg.Poll.ID] = state
	quizMutex.Unlock()
}

func handleTrainsetPollAnswer(bot *tgbotapi.BotAPI, db *sql.DB, answer *tgbotapi.PollAnswer, state *TrainsetState) {
	if len(answer.OptionIDs) > 0 && int(answer.OptionIDs[0]) == state.CorrectOption {
		state.CorrectCount++
	}

	state.CurrentIndex++

	if state.CurrentIndex < len(state.Items) {
		sendNextTrainsetQuestion(bot, db, state)
		return
	}

	// Trainset completed; clean up side-quiz state only (leave main quiz untouched).
	var activeMainMsgID int
	quizMutex.Lock()
	delete(activeTrainsets, answer.PollID)
	if activeTrainsetsByChat[state.ChatID] == state {
		delete(activeTrainsetsByChat, state.ChatID)
	}
	if mainQuiz, hasMain := activeQuizzesByChat[state.ChatID]; hasMain && mainQuiz.CurrentMessageID > 0 {
		activeMainMsgID = mainQuiz.CurrentMessageID
	}
	quizMutex.Unlock()

	completionMsg := fmt.Sprintf("🧩 Trainset completed!\n\nScore: %d/%d correct.", state.CorrectCount, len(state.Items))
	if activeMainMsgID > 0 {
		completionMsg += "\n⬆️ Tap the replied message above to continue your active quiz!"
		msg := tgbotapi.NewMessage(state.ChatID, completionMsg)
		msg.ReplyToMessageID = activeMainMsgID
		if _, err := bot.Send(msg); err != nil {
			log.Printf("Error sending trainset completion reply to %d: %v", state.ChatID, err)
			sendTextMessage(bot, state.ChatID, completionMsg)
		}
		return
	}

	sendTextMessage(bot, state.ChatID, completionMsg)
}

func handlePollAnswer(bot *tgbotapi.BotAPI, db *sql.DB, answer *tgbotapi.PollAnswer) {
	quizMutex.Lock()
	if tState, exists := activeTrainsets[answer.PollID]; exists {
		quizMutex.Unlock()
		handleTrainsetPollAnswer(bot, db, answer, tState)
		return
	}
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
		if state.Mode == QuizModeStory {
			passed, completedStory, err := advanceStoryProgress(db, state.ChatID, state.Words, state.CorrectCount)
			if err != nil {
				log.Printf("Error updating story progress for user %d: %v", state.ChatID, err)
			} else if passed {
				if completedStory {
					completionMsg += "\n🏆 You completed the entire story! Progress has been reset to Chapter 1 for your next run."
				} else {
					completionMsg += fmt.Sprintf("\n✅ Chapter %d passed! Chapter %d is now unlocked.", state.ChapterNum, state.ChapterNum+1)
				}
			} else {
				completionMsg += fmt.Sprintf("\n🔁 Score at least %d%% to unlock the next chapter. Your next /quiz will repeat Chapter %d.", int(StoryPassThreshold*100), state.ChapterNum)
			}
		} else {
			if state.CorrectCount == len(state.Words) {
				completionMsg += "\nExcellent work! Perfect score! 🌟"
			} else if state.CorrectCount >= len(state.Words)/2 {
				completionMsg += "\nGood job! Keep it up! 💪"
			} else {
				completionMsg += "\nKeep practicing, you will get better! 📚"
			}
		}
		sendTextMessage(bot, state.ChatID, completionMsg)
	}
}

// advanceStoryProgress updates the user's story_cursor if the chapter was passed.
// Returns (passed, completedEntireStory, err).
func advanceStoryProgress(db *sql.DB, chatID int64, words []Word, correctCount int) (bool, bool, error) {
	if len(words) == 0 || !IsChapterPassed(correctCount, len(words)) {
		return false, false, nil
	}

	lastWordID := words[len(words)-1].ID
	hasMore, err := HasWordsAfter(db, lastWordID)
	if err != nil {
		return true, false, err
	}

	if hasMore {
		if err := SetUserStoryCursor(db, chatID, lastWordID); err != nil {
			return true, false, err
		}
		return true, false, nil
	}

	// Reached the end of all words; reset cursor to 0 for the next pass
	if err := SetUserStoryCursor(db, chatID, 0); err != nil {
		return true, true, err
	}
	return true, true, nil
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
