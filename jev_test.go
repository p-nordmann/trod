package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeJev answers with choose, which gets the choice question's criteria and
// returns the chosen name, Jev's confidence in it, and how plausible it is
// that any value answers. It keeps every request it gets.
type fakeJev struct {
	*httptest.Server
	mu       sync.Mutex
	requests []map[string]any
}

func newFakeJev(t *testing.T, choose func(criteria map[string]string) (string, float64, float64)) *fakeJev {
	f := &fakeJev{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.requests = append(f.requests, body)
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"detail":"invalid key"}`))
			return
		}
		criteria := map[string]string{}
		for name, description := range body["questions"].(map[string]any)["answer"].(map[string]any)["criteria"].(map[string]any) {
			criteria[name] = description.(string)
		}
		choice, confidence, plausible := choose(criteria)
		json.NewEncoder(w).Encode(map[string]any{
			"model": "jev-1.14.0",
			"answers": map[string]any{
				"answer":    map[string]any{"type": "choice", "choice": choice, "confidence": confidence},
				"plausible": map[string]any{"type": "noul", "noul": plausible},
			},
		})
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeJev) settings(key string) string {
	return fmt.Sprintf("[jev]\nenabled = true\napi_key = %q\nurl = %q\n", key, f.URL+"/v1/systemone")
}

func (f *fakeJev) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func chooseValue(criteria map[string]string, value string) string {
	for name, description := range criteria {
		if strings.HasPrefix(description, `"`+value+`"`) {
			return name
		}
	}
	return "value_1"
}

func writeSettings(t *testing.T, e *testEnv, text string) string {
	settings := filepath.Join(e.root, "home", ".config", "trod", "config.toml")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	os.WriteFile(settings, []byte(text), 0o600)
	return settings
}

// TestJevSuggestsAnAnswer runs a question with a wrong key, then with the
// right one, and checks what trod asks Jev.
func TestJevSuggestsAnAnswer(t *testing.T) {
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		return chooseValue(criteria, "enx00e04c680001"), 0.92, 0.9
	})
	e := newEnv(t)
	settings := writeSettings(t, e, jev.settings("wrong-key"))

	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.keys("Enter")
	s.waitFor("? Which Ethernet port connects to the Kria?", `Jev could not answer: 401 Unauthorized: {"detail":"invalid key"}`, "Answer  wlp2s0")
	writeSettings(t, e, jev.settings("test-key"))
	s.keys("C-r")
	s.waitFor("✦ Jev suggests enx00e04c680001  92% sure\n\n  Answer  enx00e04c680001")
	s.keys("Enter")
	s.waitFor("nmcli connection add type ethernet", "profile=shared-enx00e04c680001")

	last := jev.requests[len(jev.requests)-1]
	question := last["questions"].(map[string]any)["answer"].(map[string]any)
	if last["model"] != "jev-latest" || question["type"] != "choice" || !strings.Contains(question["instructions"].(string), "Which Ethernet port") || !strings.Contains(last["state"].(string), "enx00e04c680001  ethernet") {
		t.Fatalf("unexpected request to Jev: %v", last)
	}

	os.Chmod(settings, 0o644)
	check := exec.Command(filepath.Join(binDir, "trod"), "check")
	check.Env = e.vars
	if out, err := check.CombinedOutput(); err == nil || !strings.Contains(string(out), "others can read it") {
		t.Fatalf("trod check accepts an API key in a file others can read: %v\n%s", err, out)
	}
}

// TestJevNeedsAKey sends nothing to Jev while the settings turn it on
// without a key.
func TestJevNeedsAKey(t *testing.T) {
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		return "value_1", 0.9, 0.9
	})
	e := newEnv(t)
	writeSettings(t, e, jev.settings(""))
	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.keys("Enter")
	s.waitFor("? Which Ethernet port connects to the Kria?", "Answer  wlp2s0")
	time.Sleep(500 * time.Millisecond)
	if n := jev.count(); n != 0 {
		t.Fatalf("Jev was sent %d questions without a key", n)
	}
}

// TestJevIsNotAskedAgainOnReplay goes back over an answered question, which
// trod replays without asking Jev again.
func TestJevIsNotAskedAgainOnReplay(t *testing.T) {
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		return chooseValue(criteria, "enx00e04c680001"), 0.92, 0.9
	})
	e := newEnv(t)
	writeSettings(t, e, jev.settings("test-key"))
	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.keys("Enter")
	s.waitFor("✦ Jev suggests enx00e04c680001", "Answer  enx00e04c680001")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "nmcli connection add type ethernet")
	s.keys("C-s")
	s.waitFor("NEXT STEP", `nmcli connection up "$profile"`, "↷ nmcli connection add")
	s.keys("C-b")
	s.waitGone("↷ nmcli connection add")
	s.waitFor("NEXT STEP", "nmcli connection add type ethernet", "→ enx00e04c680001")
	time.Sleep(200 * time.Millisecond)
	if jev.count() != 1 {
		t.Fatalf("Jev was asked %d times, want once", jev.count())
	}
}

// TestAutopilot takes Jev's sure answer in a recipe the settings name, keeps
// it when going back to a later step, and leaves the question to the
// operator after going back to it.
func TestAutopilot(t *testing.T) {
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		return chooseValue(criteria, "enx00e04c680001"), 0.92, 0.9
	})
	e := newEnv(t)
	writeSettings(t, e, jev.settings("test-key")+"autopilot = [\"connect_kria\"]\n")
	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "nmcli connection add type ethernet", "profile=shared-enx00e04c680001", "✦ enx00e04c680001  ·  Which Ethernet port")
	s.keys("C-s")
	s.waitFor("NEXT STEP", `nmcli connection up "$profile"`, "↷ nmcli connection add")
	s.keys("C-b")
	s.waitGone("↷ nmcli connection add")
	s.waitFor("NEXT STEP", "nmcli connection add type ethernet", "✦ enx00e04c680001  ·  Which Ethernet port", "(Jev, 92%")
	s.keys("C-b")
	s.waitFor("? Which Ethernet port connects to the Kria?", "✦ Jev suggests enx00e04c680001")
	time.Sleep(500 * time.Millisecond)
	if !strings.Contains(s.screen(), "? Which Ethernet port connects to the Kria?") {
		t.Fatalf("autopilot answered the question the operator went back to:\n%s", s.screen())
	}
}

// TestCheckReportsUnknownAutopilotRecipes has trod check point out a name
// in autopilot that no recipe has.
func TestCheckReportsUnknownAutopilotRecipes(t *testing.T) {
	e := newEnv(t)
	writeSettings(t, e, "[jev]\nautopilot = [\"connect_kria\", \"connect_kira\"]\n")
	check := exec.Command(filepath.Join(binDir, "trod"), "check")
	check.Env = e.vars
	out, err := check.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "autopilot: no recipe is named connect_kira") || strings.Contains(string(out), "named connect_kria") {
		t.Fatalf("trod check: %v\n%s", err, out)
	}
}

// TestAutopilotLeavesTheQuestion waits for the operator in a recipe the
// settings do not name, and when Jev is unsure.
func TestAutopilotLeavesTheQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		recipe     string
		confidence float64
		line       string
	}{
		"recipe not named": {"write_image", 0.92, "✦ Jev suggests enx00e04c680001"},
		"jev unsure":       {"connect_kria", 0.55, "✦ Jev's best guess enx00e04c680001"},
	} {
		t.Run(name, func(t *testing.T) {
			jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
				return chooseValue(criteria, "enx00e04c680001"), c.confidence, 0.9
			})
			e := newEnv(t)
			writeSettings(t, e, jev.settings("test-key")+fmt.Sprintf("autopilot = [%q]\n", c.recipe))
			s := e.open("bash")
			s.startRecipe("connect kria", "Connect to a Kria board")
			s.waitFor("NEXT STEP", "nmcli device status")
			s.keys("Enter")
			s.waitFor("? Which Ethernet port connects to the Kria?", c.line)
			time.Sleep(500 * time.Millisecond)
			if !strings.Contains(s.screen(), "? Which Ethernet port connects to the Kria?") {
				t.Fatalf("autopilot answered the question:\n%s", s.screen())
			}
		})
	}
}

// TestJevUnsureOrWithoutAnswer picks Jev's best guess when it is unsure,
// then, after a refresh, when it finds no clear answer, and says so.
func TestJevUnsureOrWithoutAnswer(t *testing.T) {
	var asked atomic.Int32
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		if asked.Add(1) > 1 {
			return chooseValue(criteria, "item-7"), 0.9, 0.2
		}
		return chooseValue(criteria, "item-150"), 0.55, 0.9
	})
	e := newEnv(t)
	writeSettings(t, e, jev.settings("test-key"))
	s := e.open("bash")
	s.startRecipe("long list", "Pick from a long list")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("✦ Jev's best guess item-150  55% sure, check it", "Answer  item-150\n")
	s.keys("C-r")
	s.waitFor("✦ Jev finds no clear answer here, best guess item-7\n", "Answer  item-7\n")
}

// TestQuestionsWorkWithoutJev answers questions while Jev cannot be reached
// and while it never answers: the tray must not wait for it.
func TestQuestionsWorkWithoutJev(t *testing.T) {
	stuck := make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-stuck }))
	t.Cleanup(hanging.Close)
	t.Cleanup(func() { close(stuck) })
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	for name, url := range map[string]string{"unreachable": closed.URL, "silent": hanging.URL} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			writeSettings(t, e, fmt.Sprintf("[jev]\nenabled = true\napi_key = \"test-key\"\nurl = %q\n", url))
			s := e.open("bash")
			s.startRecipe("connect kria", "Connect to a Kria board")
			s.waitFor("NEXT STEP", "nmcli device status")
			s.keys("Enter")
			s.waitFor("? Which Ethernet port connects to the Kria?", "Answer  wlp2s0")
			if name == "unreachable" {
				s.waitFor("Jev could not answer:", "connection refused")
			}
			s.keys("Down", "Down")
			s.waitFor("Answer  enx00e04c680001")
			s.keys("Enter")
			s.waitFor("nmcli connection add type ethernet", "profile=shared-enx00e04c680001")
		})
	}
}

// TestJevOffInARecipe keeps the output of the questions between @jev off
// and @jev on from Jev.
func TestJevOffInARecipe(t *testing.T) {
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		return chooseValue(criteria, "public-2"), 0.9, 0.9
	})
	e := newEnv(t)
	writeSettings(t, e, jev.settings("test-key"))
	s := e.open("bash")
	s.startRecipe("keep an output", "Keep an output from Jev")
	s.waitFor("NEXT STEP", "secret-1")
	s.keys("Enter")
	s.waitFor("? Which secret?", "Answer  secret-1")
	if screen := s.screen(); strings.Contains(screen, "✦ Jev") {
		t.Fatalf("Jev reads an output it should not:\n%s", s.screen())
	}
	s.keys("Enter")
	s.waitFor("NEXT STEP", "public-1")
	s.keys("Enter")
	s.waitFor("? Which public value?", "✦ Jev suggests public-2", "Answer  public-2")
	for _, request := range jev.requests {
		if strings.Contains(fmt.Sprint(request), "secret") {
			t.Fatalf("Jev was sent a secret: %v", request)
		}
	}
	if jev.count() != 1 {
		t.Fatalf("Jev was asked %d times, want once", jev.count())
	}
}

// TestJevChoosesAmongManyValues gives Jev more values than it takes at once:
// only the group holding the answer finds it plausible.
func TestJevChoosesAmongManyValues(t *testing.T) {
	jev := newFakeJev(t, func(criteria map[string]string) (string, float64, float64) {
		choice := chooseValue(criteria, "value-512")
		if !strings.Contains(criteria[choice], "value-512") {
			return choice, 0.4, 0.2
		}
		return choice, 0.97, 0.9
	})
	var lines []string
	for i := 1; i <= 600; i++ {
		lines = append(lines, fmt.Sprintf("value-%d", i))
	}
	settings := jevSettings{APIKey: "test-key", Model: "jev-latest", URL: jev.URL}
	s := suggestAnswer(settings, "Which value?", "word", strings.Join(lines, "\n"))
	if s == nil || s.Error != "" || lines[s.Line] != "value-512" {
		t.Fatalf("got %+v", s)
	}
	if jev.count() != 3 {
		t.Fatalf("Jev was asked %d times, want once for each of 3 groups", jev.count())
	}
}
