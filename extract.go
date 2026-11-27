package main

import (
	"fmt"
	"log"
	"strings"
)

// BuildSkeletonBundle creates a StoryBundle with empty words arrays from matching hy/ru line slices.
func BuildSkeletonBundle(hyLines, ruLines []string, source string) (*StoryBundle, error) {
	if len(hyLines) != len(ruLines) {
		return nil, fmt.Errorf("file line counts do not match: Armenian has %d lines, Russian has %d lines", len(hyLines), len(ruLines))
	}
	if len(hyLines) == 0 {
		return nil, fmt.Errorf("files are empty")
	}

	bundle := &StoryBundle{
		Version: CurrentBundleVersion,
		Source:  source,
		Lines:   make([]BundleLine, len(hyLines)),
	}
	for i := range hyLines {
		bundle.Lines[i] = BundleLine{
			Armenian: hyLines[i],
			Russian:  ruLines[i],
			Words:    []BundleWord{},
		}
	}
	return bundle, nil
}

// BuildExtractionPrompt returns a ready-to-paste prompt for manually or AI-assisted
// extraction of Armenian lemmas, Russian translations, word types, surface forms, and notes.
func BuildExtractionPrompt(bundle *StoryBundle) string {
	var sb strings.Builder
	sb.WriteString("Extract the useful Armenian vocabulary words and phrases from each line below into the exact JSON format shown.\n")
	sb.WriteString("Rules:\n")
	sb.WriteString("- Use the canonical base form (lemma) in `lemma` (e.g. infinitive for verbs, nominative singular for nouns).\n")
	sb.WriteString("- Put the Russian translation of the lemma in `translation`.\n")
	sb.WriteString("- Set `type` to one of: noun, verb, adjective, adverb, phrase, pronoun, particle, other.\n")
	sb.WriteString("- Put the exact inflected form as it appears in the Armenian line in `surface_form`.\n")
	sb.WriteString("- Optionally add a brief grammar/context note in `note` (e.g. \"definite singular\", \"present 3rd sg.\").\n")
	sb.WriteString("- Keep `armenian` and `russian` text verbatim from the input.\n\n")
	sb.WriteString("Output JSON schema:\n")
	sb.WriteString("{\n")
	sb.WriteString(fmt.Sprintf("  \"version\": %d,\n", CurrentBundleVersion))
	sb.WriteString(fmt.Sprintf("  \"source\": %q,\n", bundle.Source))
	sb.WriteString("  \"lines\": [\n")
	sb.WriteString("    {\n")
	sb.WriteString("      \"armenian\": \"...\",\n")
	sb.WriteString("      \"russian\": \"...\",\n")
	sb.WriteString("      \"words\": [\n")
	sb.WriteString("        {\"lemma\": \"...\", \"translation\": \"...\", \"type\": \"noun\", \"surface_form\": \"...\", \"note\": \"...\"}\n")
	sb.WriteString("      ]\n")
	sb.WriteString("    }\n")
	sb.WriteString("  ]\n")
	sb.WriteString("}\n\n")
	sb.WriteString("Lines:\n")
	for i, line := range bundle.Lines {
		sb.WriteString(fmt.Sprintf("%d. HY: %s\n   RU: %s\n", i+1, line.Armenian, line.Russian))
	}
	return sb.String()
}

func handleExtractCommand(args []string) {
	var outputPath string
	var pos []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-o" || arg == "--output":
			if i+1 >= len(args) {
				log.Fatal("Missing value for -o flag")
			}
			i++
			outputPath = args[i]
		case strings.HasPrefix(arg, "-o="):
			outputPath = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "--output="):
			outputPath = strings.TrimPrefix(arg, "--output=")
		case arg == "--manual" || arg == "-manual":
			// Accepted for clarity; manual mode is currently the default.
		default:
			pos = append(pos, arg)
		}
	}

	if len(pos) < 2 {
		log.Fatal("Usage: extract <armenian_file_path> <russian_file_path> [source_name] [-o output.json]")
	}

	armenianPath := pos[0]
	russianPath := pos[1]
	source := "file"
	if len(pos) >= 3 {
		source = pos[2]
	}

	hyLines, err := ReadNonEmptyLines(armenianPath)
	if err != nil {
		log.Fatalf("Error reading Armenian file: %v", err)
	}
	ruLines, err := ReadNonEmptyLines(russianPath)
	if err != nil {
		log.Fatalf("Error reading Russian file: %v", err)
	}

	bundle, err := BuildSkeletonBundle(hyLines, ruLines, source)
	if err != nil {
		log.Fatalf("Error building bundle: %v", err)
	}

	out := outputPath
	if out == "" {
		out = fmt.Sprintf("%s.bundle.json", source)
	}

	if err := SaveBundle(out, bundle); err != nil {
		log.Fatalf("Error saving skeleton bundle: %v", err)
	}

	fmt.Printf("Saved skeleton bundle with %d lines to %s.\n\n", len(bundle.Lines), out)
	fmt.Println("=== Copy-paste prompt (or fill the JSON manually) ===")
	fmt.Println(BuildExtractionPrompt(bundle))
	fmt.Printf("Once filled, run: ./dict import %s\n", out)
}
