package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// jevSettings is the [jev] table of the settings. Jev, from TypeSafe,
// suggests which value in a command's output answers a question.
type jevSettings struct {
	Enabled bool   `toml:"enabled"`
	APIKey  string `toml:"api_key"`
	Model   string `toml:"model"`
	URL     string `toml:"url"`
	// Autopilot names the recipes whose questions take Jev's answer by
	// themselves when Jev is sure of it.
	Autopilot []string `toml:"autopilot"`
}

// A suggestion is the value Jev thinks most likely answers a question, as a
// place in the output's cleaned lines, with how sure Jev is of it and how
// plausible it finds that any value answers at all; or why Jev could not
// answer.
type suggestion struct {
	Line       int     `json:"line"`
	Start      int     `json:"start"`
	End        int     `json:"end"`
	Confidence float64 `json:"confidence"`
	Plausible  float64 `json:"plausible"`
	Error      string  `json:"error,omitempty"`
}

// A suggestion at sureEnough or above is shown as sure. Below
// plausibleEnough, the output most likely holds no answer.
const (
	sureEnough      = 0.7
	plausibleEnough = 0.45
)

const maxJevChoices = 255

func (s *suggestion) isSure() bool {
	return s != nil && s.Error == "" && s.Plausible >= plausibleEnough && s.Confidence >= sureEnough
}

type option struct {
	value string
	place span
}

// suggestAnswer asks Jev which of the values a question offers most likely
// answers it. It returns nil when there is nothing to choose between. When
// there are more values than Jev takes at once, it picks the best of each
// group, then the best of those from the groups that plausibly hold the
// answer.
func suggestAnswer(jev jevSettings, question, expect, output string) *suggestion {
	lines := cleanOutput(output)
	var options []option
	seen := map[string]bool{}
	for _, c := range findCandidates(lines, expect) {
		value := lines[c.line][c.start:c.end]
		if !seen[value] {
			seen[value] = true
			options = append(options, option{value, c})
		}
	}
	if len(options) < 2 {
		return nil
	}
	for len(options) > maxJevChoices {
		var best, plausible []option
		var last jevAnswer
		for start := 0; start < len(options); start += maxJevChoices {
			group := options[start:min(start+maxJevChoices, len(options))]
			answer, err := chooseOption(jev, question, lines, group)
			if err != nil {
				return &suggestion{Error: err.Error()}
			}
			best = append(best, group[answer.chosen])
			if answer.plausible >= plausibleEnough {
				plausible = append(plausible, group[answer.chosen])
				last = answer
			}
		}
		options = best
		if len(plausible) == 1 {
			return &suggestion{Line: plausible[0].place.line, Start: plausible[0].place.start, End: plausible[0].place.end, Confidence: last.confidence, Plausible: last.plausible}
		}
		if len(plausible) > 1 {
			options = plausible
		}
	}
	answer, err := chooseOption(jev, question, lines, options)
	if err != nil {
		return &suggestion{Error: err.Error()}
	}
	place := options[answer.chosen].place
	return &suggestion{Line: place.line, Start: place.start, End: place.end, Confidence: answer.confidence, Plausible: answer.plausible}
}

type jevAnswer struct {
	chosen                int
	confidence, plausible float64
}

func chooseOption(jev jevSettings, question string, lines []string, options []option) (jevAnswer, error) {
	criteria := map[string]string{}
	for i, o := range options {
		criteria[fmt.Sprintf("value_%d", i+1)] = fmt.Sprintf("%q, on the line %q", o.value, strings.TrimSpace(lines[o.place.line]))
	}
	questions := map[string]any{
		"answer": map[string]any{
			"type": "choice",
			"instructions": question + "\nThe state is the output of a command. Choose the value that is itself the answer, " +
				"such as the name, address or number asked for, not a word that only describes it.",
			"criteria": criteria,
		},
		"plausible": map[string]any{
			"type":         "noul",
			"instructions": "The state is the output of a command. Is it plausible that one of the values in it answers this question: " + question,
		},
	}
	body, _ := json.Marshal(map[string]any{"model": jev.Model, "state": strings.Join(lines, "\n"), "questions": questions})
	result, err := askJev(jev, body)
	if err != nil {
		return jevAnswer{}, err
	}
	var chosen int
	if _, err := fmt.Sscanf(result.Answer.Choice, "value_%d", &chosen); err != nil || chosen < 1 || chosen > len(options) {
		return jevAnswer{}, fmt.Errorf("Jev chose %q, which is not one of the values", result.Answer.Choice)
	}
	return jevAnswer{chosen - 1, result.Answer.Confidence, result.Plausible.Noul}, nil
}

type jevResult struct {
	Answer struct {
		Choice     string  `json:"choice"`
		Confidence float64 `json:"confidence"`
	} `json:"answer"`
	Plausible struct {
		Noul float64 `json:"noul"`
	} `json:"plausible"`
}

func askJev(jev jevSettings, body []byte) (jevResult, error) {
	request, err := http.NewRequest("POST", jev.URL, bytes.NewReader(body))
	if err != nil {
		return jevResult{}, err
	}
	request.Header.Set("Authorization", "Bearer "+jev.APIKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("TypeSafe-Danger-Zone-Long-Context", "true")
	client := &http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return jevResult{}, err
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK {
		return jevResult{}, fmt.Errorf("%s: %s", response.Status, strings.TrimSpace(string(data)))
	}
	var result struct {
		Answers jevResult `json:"answers"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return jevResult{}, fmt.Errorf("unexpected answer from Jev: %v", err)
	}
	return result.Answers, nil
}
