package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type evalResult struct {
	Kind, Mode, Question string
	Answers              []string
	Offered              int
	Reachable            bool
	Default              string
	DefaultRight         bool
	Jev                  string
	JevRight             bool
	Confidence           float64
	Plausible            float64
	Error                string
	Millis               int64
	Output               string
}

// TestJevEval measures how often Jev picks the right answer, on synthetic
// questions, against trod's own first pick. It calls the real Jev, so it runs
// only when asked:
//
//	JEV_EVAL=1 TYPESAFE_API_KEY=... go test -run TestJevEval -v
//
// EVAL_N sets how many questions of each kind, EVAL_ONLY limits the kinds,
// and EVAL_OUT names a file to write every result to, as JSON lines.
func TestJevEval(t *testing.T) {
	key := os.Getenv("TYPESAFE_API_KEY")
	if os.Getenv("JEV_EVAL") == "" || key == "" {
		t.Skip("set JEV_EVAL=1 and TYPESAFE_API_KEY to evaluate Jev")
	}
	jev := defaultConfig().Jev
	jev.APIKey = key
	n, _ := strconv.Atoi(os.Getenv("EVAL_N"))
	if n == 0 {
		n = 8
	}
	only := os.Getenv("EVAL_ONLY")
	var cases []evalCase
	var modes []string
	kinds := make([]string, 0, len(evalCases))
	for kind := range evalCases {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		if only != "" && !strings.Contains(only, kind) {
			continue
		}
		for i := 0; i < n; i++ {
			c := evalCases[kind](rand.New(rand.NewPCG(uint64(i), uint64(len(kind)))))
			cases = append(cases, c)
			modes = append(modes, c.expect)
			if c.expect != "word" {
				cases = append(cases, c)
				modes = append(modes, "word")
			}
		}
	}

	results := make([]evalResult, len(cases))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range cases {
		wg.Add(1)
		slots <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-slots }()
			c, mode := cases[i], modes[i]
			lines := cleanOutput(c.output)
			offered := map[string]bool{}
			for _, s := range findCandidates(lines, mode) {
				offered[lines[s.line][s.start:s.end]] = true
			}
			res := evalResult{Kind: c.kind, Mode: mode, Question: c.question, Answers: c.answers, Offered: len(offered), Output: c.output}
			for _, a := range c.answers {
				res.Reachable = res.Reachable || offered[a]
			}
			res.Default = newQuestion(&request{Output: c.output, Expect: mode}).selection()
			res.DefaultRight = slices.Contains(c.answers, res.Default)
			start := time.Now()
			s := suggestAnswer(jev, c.question, mode, c.output)
			res.Millis = time.Since(start).Milliseconds()
			switch {
			case s == nil:
				res.Error = "no suggestion"
			case s.Error != "":
				res.Error = s.Error
			default:
				res.Jev = lines[s.Line][s.Start:s.End]
				res.Confidence, res.Plausible = s.Confidence, s.Plausible
				if len(c.answers) == 0 {
					res.JevRight = s.Plausible < plausibleEnough
				} else {
					res.JevRight = slices.Contains(c.answers, res.Jev)
				}
			}
			results[i] = res
		}(i)
	}
	wg.Wait()

	out, _ := os.Create(os.Getenv("EVAL_OUT"))
	if out != nil {
		for _, r := range results {
			line, _ := json.Marshal(r)
			out.Write(append(line, '\n'))
		}
		out.Close()
	}
	printReport(results)
}

func printReport(results []evalResult) {
	type tally struct {
		n, reachable, defaultRight, jevRight, errors int
		confidence                                   float64
	}
	groups := map[string]*tally{}
	var keys []string
	var latencies []int64
	for _, r := range results {
		mode := "precise"
		if r.Mode == "word" {
			mode = "word"
		}
		for _, k := range []string{r.Kind + " / " + mode, "ALL / " + mode} {
			g := groups[k]
			if g == nil {
				g = &tally{}
				groups[k] = g
				keys = append(keys, k)
			}
			g.n++
			if r.Reachable {
				g.reachable++
			}
			if r.DefaultRight {
				g.defaultRight++
			}
			if r.JevRight {
				g.jevRight++
			}
			if r.Error != "" {
				g.errors++
			}
			g.confidence += r.Confidence
		}
		if r.Error == "" {
			latencies = append(latencies, r.Millis)
		}
	}
	sort.Strings(keys)
	fmt.Printf("%-38s %4s %9s %8s %6s %6s %6s\n", "case / expect", "n", "reachable", "default", "jev", "errors", "conf")
	for _, k := range keys {
		g := groups[k]
		fmt.Printf("%-38s %4d %9d %8d %6d %6d %6.2f\n", k, g.n, g.reachable, g.defaultRight, g.jevRight, g.errors, g.confidence/float64(g.n))
	}
	buckets := []float64{0, 0.5, 0.7, 0.8, 0.9, 0.95, 1.01}
	fmt.Println("\nconfidence      n  right")
	for i := 0; i+1 < len(buckets); i++ {
		n, right := 0, 0
		for _, r := range results {
			if r.Error == "" && r.Confidence >= buckets[i] && r.Confidence < buckets[i+1] {
				n++
				if r.JevRight {
					right++
				}
			}
		}
		fmt.Printf("%.2f-%.2f  %5d  %5d\n", buckets[i], buckets[i+1], n, right)
	}
	slices.Sort(latencies)
	if len(latencies) > 0 {
		fmt.Printf("\nlatency ms: p50 %d  p90 %d  max %d  (%d calls)\n", latencies[len(latencies)/2], latencies[len(latencies)*9/10], latencies[len(latencies)-1], len(latencies))
	}
}
