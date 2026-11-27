package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const CurrentBundleVersion = 1

// StoryBundle is the portable JSON format for story lines, their vocabulary words,
// and database backups.
type StoryBundle struct {
	Version int          `json:"version"`
	Source  string       `json:"source,omitempty"`
	Lines   []BundleLine `json:"lines"`
}

// BundleLine represents one Armenian/Russian line pair and its extracted vocabulary.
type BundleLine struct {
	Armenian string       `json:"armenian"`
	Russian  string       `json:"russian"`
	Source   string       `json:"source,omitempty"`
	Words    []BundleWord `json:"words"`
}

// BundleWord represents a canonical vocabulary word (lemma) as it appears in a line.
type BundleWord struct {
	Lemma       string `json:"lemma"`
	Translation string `json:"translation"`
	Type        string `json:"type"`
	SurfaceForm string `json:"surface_form,omitempty"`
	Note        string `json:"note,omitempty"`
}

var validWordTypes = map[string]bool{
	"noun":      true,
	"verb":      true,
	"adjective": true,
	"adverb":    true,
	"phrase":    true,
	"pronoun":   true,
	"particle":  true,
	"other":     true,
}

// NormalizeWordType canonicalizes a word type string into one of the supported categories.
func NormalizeWordType(raw string) string {
	t := strings.ToLower(strings.TrimSpace(raw))
	if validWordTypes[t] {
		return t
	}
	switch t {
	case "adj":
		return "adjective"
	case "adv":
		return "adverb"
	case "expr", "expression", "idiom":
		return "phrase"
	case "pron":
		return "pronoun"
	default:
		return "other"
	}
}

// ValidateAndNormalizeBundle trims whitespace, normalizes types, and checks required fields.
func ValidateAndNormalizeBundle(b *StoryBundle) error {
	if b == nil {
		return fmt.Errorf("bundle is nil")
	}
	if b.Version == 0 {
		b.Version = CurrentBundleVersion
	}
	b.Source = strings.TrimSpace(b.Source)
	if len(b.Lines) == 0 {
		return fmt.Errorf("bundle contains no lines")
	}

	for i := range b.Lines {
		line := &b.Lines[i]
		line.Armenian = strings.TrimSpace(line.Armenian)
		line.Russian = strings.TrimSpace(line.Russian)
		line.Source = strings.TrimSpace(line.Source)
		if line.Source == "" {
			line.Source = b.Source
		}
		if line.Armenian == "" || line.Russian == "" {
			return fmt.Errorf("line %d is missing armenian or russian text", i+1)
		}

		for j := range line.Words {
			w := &line.Words[j]
			w.Lemma = strings.TrimSpace(w.Lemma)
			w.Translation = strings.TrimSpace(w.Translation)
			w.Type = NormalizeWordType(w.Type)
			w.SurfaceForm = strings.TrimSpace(w.SurfaceForm)
			w.Note = strings.TrimSpace(w.Note)
			if w.Lemma == "" || w.Translation == "" {
				return fmt.Errorf("line %d word %d is missing lemma or translation", i+1, j+1)
			}
		}
	}

	return nil
}

// LoadBundle reads, parses, and validates a StoryBundle JSON file.
func LoadBundle(path string) (*StoryBundle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read bundle file %s: %w", path, err)
	}
	var b StoryBundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("failed to parse bundle JSON %s: %w", path, err)
	}
	if err := ValidateAndNormalizeBundle(&b); err != nil {
		return nil, fmt.Errorf("invalid bundle %s: %w", path, err)
	}
	return &b, nil
}

// SaveBundle writes a StoryBundle to disk as indented UTF-8 JSON.
func SaveBundle(path string, b *StoryBundle) error {
	if b.Version == 0 {
		b.Version = CurrentBundleVersion
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal bundle: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("failed to write bundle file %s: %w", path, err)
	}
	return nil
}

// ReadNonEmptyLines reads trimmed non-empty lines from a text file.
func ReadNonEmptyLines(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" {
			lines = append(lines, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}
