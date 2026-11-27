package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func TestBundleImportExportAndLemmaDeduplication(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Pre-populate a line as if it was uploaded previously with legacy `upload`,
	// and verify importing a bundle preserves its ID.
	if err := InsertWord(db, "line-1-hy", "line-1-ru", "rooster"); err != nil {
		t.Fatalf("InsertWord failed: %v", err)
	}
	origLine, err := GetLineByArmenian(db, "line-1-hy")
	if err != nil || origLine == nil {
		t.Fatalf("GetLineByArmenian failed: %v", err)
	}

	bundle := &StoryBundle{
		Version: CurrentBundleVersion,
		Source:  "rooster",
		Lines: []BundleLine{
			{
				Armenian: "line-1-hy",
				Russian:  "line-1-ru-updated",
				Words: []BundleWord{
					{Lemma: "աքլոր", Translation: "петух", Type: "noun", SurfaceForm: "աքլո՛ր", Note: "indef sg"},
					{Lemma: "գտնել", Translation: "находить", Type: "verb", SurfaceForm: "է գտնում", Note: "pres 3sg"},
				},
			},
			{
				Armenian: "line-2-hy",
				Russian:  "line-2-ru",
				Words: []BundleWord{
					{Lemma: "աքլոր", Translation: "петух", Type: "noun", SurfaceForm: "աքլորը", Note: "def sg"},
					{Lemma: "ոսկի", Translation: "золото", Type: "noun", SurfaceForm: "ոսկի"},
				},
			},
		},
	}

	linesCount, linksCount, err := ImportBundle(db, bundle)
	if err != nil {
		t.Fatalf("ImportBundle failed: %v", err)
	}
	if linesCount != 2 || linksCount != 4 {
		t.Fatalf("expected 2 lines and 4 links, got %d lines and %d links", linesCount, linksCount)
	}

	// Verify existing line ID was preserved.
	updatedLine, err := GetLineByArmenian(db, "line-1-hy")
	if err != nil || updatedLine == nil {
		t.Fatalf("GetLineByArmenian after import failed: %v", err)
	}
	if updatedLine.ID != origLine.ID {
		t.Fatalf("expected preserved line ID %d, got %d", origLine.ID, updatedLine.ID)
	}
	if updatedLine.Russian != "line-1-ru-updated" {
		t.Fatalf("expected updated Russian translation, got %q", updatedLine.Russian)
	}

	// Verify lemma deduplication: 3 distinct lemmas (աքլոր, գտնել, ոսկի) across 4 links.
	vocabCount, err := GetTotalVocabCount(db)
	if err != nil {
		t.Fatalf("GetTotalVocabCount failed: %v", err)
	}
	if vocabCount != 3 {
		t.Fatalf("expected 3 deduplicated vocab_words, got %d", vocabCount)
	}

	// Verify line 1 vocab items in order.
	items, err := GetLineVocab(db, updatedLine.ID)
	if err != nil {
		t.Fatalf("GetLineVocab failed: %v", err)
	}
	if len(items) != 2 || items[0].Lemma != "աքլոր" || items[0].SurfaceForm != "աքլո՛ր" || items[1].Lemma != "գտնել" {
		t.Fatalf("unexpected line 1 vocab items: %+v", items)
	}

	// Export to JSON, save, reload, and import into a fresh DB.
	exported, err := ExportBundle(db, "")
	if err != nil {
		t.Fatalf("ExportBundle failed: %v", err)
	}
	backupPath := filepath.Join(t.TempDir(), "backup.json")
	if err := SaveBundle(backupPath, exported); err != nil {
		t.Fatalf("SaveBundle failed: %v", err)
	}
	reloaded, err := LoadBundle(backupPath)
	if err != nil {
		t.Fatalf("LoadBundle failed: %v", err)
	}

	db2Path := filepath.Join(t.TempDir(), "restored.db")
	db2, err := InitDB(db2Path)
	if err != nil {
		t.Fatalf("InitDB db2 failed: %v", err)
	}
	defer db2.Close()

	l2, v2, err := ImportBundle(db2, reloaded)
	if err != nil {
		t.Fatalf("ImportBundle into db2 failed: %v", err)
	}
	if l2 != 2 || v2 != 4 {
		t.Fatalf("expected restored 2 lines / 4 links, got %d / %d", l2, v2)
	}
}

func TestGetVocabDistractorsSameTypeAcrossSetsWithFallback(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "distractors.db")
	db, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	// Import two different stories/sets to verify distractors pull across sets when types match.
	b1 := &StoryBundle{
		Version: 1,
		Source:  "story1",
		Lines: []BundleLine{{
			Armenian: "s1-l1",
			Russian:  "s1-r1",
			Words: []BundleWord{
				{Lemma: "v1", Translation: "бежать", Type: "verb"},
				{Lemma: "n1", Translation: "дом", Type: "noun"},
			},
		}},
	}
	b2 := &StoryBundle{
		Version: 1,
		Source:  "story2",
		Lines: []BundleLine{{
			Armenian: "s2-l1",
			Russian:  "s2-r1",
			Words: []BundleWord{
				{Lemma: "v2", Translation: "идти", Type: "verb"},
				{Lemma: "v3", Translation: "читать", Type: "verb"},
				{Lemma: "v4", Translation: "писать", Type: "verb"},
				{Lemma: "n2", Translation: "лес", Type: "noun"},
			},
		}},
	}
	if _, _, err := ImportBundle(db, b1); err != nil {
		t.Fatalf("ImportBundle b1 failed: %v", err)
	}
	if _, _, err := ImportBundle(db, b2); err != nil {
		t.Fatalf("ImportBundle b2 failed: %v", err)
	}

	// For a verb (v1 = "бежать"), all 3 distractors should be verbs from story2.
	verbDistractors, err := GetVocabDistractors(db, "бежать", "verb", 3)
	if err != nil {
		t.Fatalf("GetVocabDistractors verb failed: %v", err)
	}
	if len(verbDistractors) != 3 {
		t.Fatalf("expected 3 verb distractors, got %d: %v", len(verbDistractors), verbDistractors)
	}
	allowedVerbs := map[string]bool{"идти": true, "читать": true, "писать": true}
	for _, d := range verbDistractors {
		if !allowedVerbs[d] {
			t.Fatalf("expected only verb distractors when 3 exist across sets, got %q (all: %v)", d, verbDistractors)
		}
	}

	// For a noun (n1 = "дом"), only 1 other noun exists ("лес"), so 2 fallback distractors should be added.
	nounDistractors, err := GetVocabDistractors(db, "дом", "noun", 3)
	if err != nil {
		t.Fatalf("GetVocabDistractors noun failed: %v", err)
	}
	if len(nounDistractors) != 3 {
		t.Fatalf("expected 3 noun distractors with fallback, got %d: %v", len(nounDistractors), nounDistractors)
	}
	foundOtherNoun := false
	for _, d := range nounDistractors {
		if d == "дом" {
			t.Fatalf("correct answer leaked into distractors: %v", nounDistractors)
		}
		if d == "лес" {
			foundOtherNoun = true
		}
	}
	if !foundOtherNoun {
		t.Fatalf("expected same-type distractor 'лес' to be included before fallback, got %v", nounDistractors)
	}
}

func TestResolveLineFromReplyAndFormatting(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "reply.db")
	db, err := InitDB(dbPath)
	if err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.Close()

	if err := InsertWord(db, "Աքլորը կանչում է.", "Петух кричит:", "rooster"); err != nil {
		t.Fatalf("InsertWord failed: %v", err)
	}
	line, err := GetLineByArmenian(db, "Աքլորը կանչում է.")
	if err != nil || line == nil {
		t.Fatalf("GetLineByArmenian failed: %v", err)
	}

	// 1. Resolve via sent_polls mapping.
	if err := SaveSentPoll(db, 1001, 42, line.ID); err != nil {
		t.Fatalf("SaveSentPoll failed: %v", err)
	}
	resolved, err := resolveLineFromReply(db, 1001, &tgbotapi.Message{MessageID: 42})
	if err != nil || resolved == nil || resolved.ID != line.ID {
		t.Fatalf("expected resolution via sent_polls to return line %d, got %+v (err=%v)", line.ID, resolved, err)
	}

	// 2. Fallback resolve via Poll.Question for legacy polls not in sent_polls.
	legacyReply := &tgbotapi.Message{
		MessageID: 999,
		Poll: &tgbotapi.Poll{
			Question: "Translate: Աքլորը կանչում է.",
		},
	}
	resolvedLegacy, err := resolveLineFromReply(db, 1001, legacyReply)
	if err != nil || resolvedLegacy == nil || resolvedLegacy.ID != line.ID {
		t.Fatalf("expected fallback resolution via Poll.Question to return line %d, got %+v (err=%v)", line.ID, resolvedLegacy, err)
	}

	// 3. Question formatting.
	qDiff := formatTrainsetQuestion(LineVocabItem{
		Lemma:       "գտնել",
		WordType:    "verb",
		SurfaceForm: "գտե՜լ",
	})
	if qDiff != "Translate (verb): գտնել [in line: գտե՜լ]" {
		t.Fatalf("unexpected formatted question: %q", qDiff)
	}

	qSame := formatTrainsetQuestion(LineVocabItem{
		Lemma:       "փող",
		WordType:    "noun",
		SurfaceForm: "փող",
	})
	if qSame != "Translate (noun): փող" {
		t.Fatalf("expected redundant surface_form to be omitted, got %q", qSame)
	}
}

func TestExtractSkeletonAndRoosterBundleValid(t *testing.T) {
	skeleton, err := BuildSkeletonBundle([]string{"hy1", "hy2"}, []string{"ru1", "ru2"}, "demo")
	if err != nil {
		t.Fatalf("BuildSkeletonBundle failed: %v", err)
	}
	if len(skeleton.Lines) != 2 || skeleton.Source != "demo" {
		t.Fatalf("unexpected skeleton: %+v", skeleton)
	}
	prompt := BuildExtractionPrompt(skeleton)
	if !strings.Contains(prompt, "hy1") || !strings.Contains(prompt, "surface_form") {
		t.Fatalf("prompt missing expected content: %s", prompt)
	}

	// Validate the bundled rooster.bundle.json file when present alongside the repo.
	t.Run("rooster_bundle", func(t *testing.T) {
		roosterPath := filepath.Join("..", "words", "rooster", "rooster.bundle.json")
		if _, err := os.Stat(roosterPath); os.IsNotExist(err) {
			t.Skipf("skipping external bundle validation: %s not present", roosterPath)
		}
		roosterBundle, err := LoadBundle(roosterPath)
		if err != nil {
			t.Fatalf("LoadBundle(%s) failed: %v", roosterPath, err)
		}
		if len(roosterBundle.Lines) != 10 {
			t.Fatalf("expected 10 lines in rooster.bundle.json, got %d", len(roosterBundle.Lines))
		}

		dbPath := filepath.Join(t.TempDir(), "rooster.db")
		db, err := InitDB(dbPath)
		if err != nil {
			t.Fatalf("InitDB failed: %v", err)
		}
		defer db.Close()

		linesCount, linksCount, err := ImportBundle(db, roosterBundle)
		if err != nil {
			t.Fatalf("ImportBundle rooster failed: %v", err)
		}
		if linesCount != 10 || linksCount == 0 {
			t.Fatalf("expected 10 lines and >0 vocab links, got %d lines, %d links", linesCount, linksCount)
		}
	})
}
