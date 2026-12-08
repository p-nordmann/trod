package main

import (
	"reflect"
	"strings"
	"testing"
)

func pickable(output, expect string) []string {
	lines := strings.Split(output, "\n")
	var values []string
	for _, s := range findCandidates(lines, expect) {
		values = append(values, lines[s.line][s.start:s.end])
	}
	return values
}

func TestPresetsPickWholeValues(t *testing.T) {
	cases := []struct {
		expect, output string
		want           []string
	}{
		{"ipv4", "10.42.0.17 dev enx0 lladdr 2c:cf:67:0a:11:3b REACHABLE\n999.1.1.1 bad", []string{"10.42.0.17"}},
		{"mac", "10.42.0.17 dev enx0 lladdr 2c:cf:67:0a:11:3b REACHABLE\nether 00-E0-4C-68-07-71", []string{"2c:cf:67:0a:11:3b", "00-E0-4C-68-07-71"}},
		{"number", "eth0: mtu 1500 qlen -3, 10.42.0.17 load 0.75%", []string{"1500", "-3", "0.75"}},
		{"url", "Open https://example.com/a?b=c, or (ssh://root@10.42.0.17:22).", []string{"https://example.com/a?b=c", "ssh://root@10.42.0.17:22"}},
		{"path", `saved to "/tmp/My Files/a b.txt" and /var/log/syslog.` + "\nPATH=/usr/bin:/bin ~/notes ./run.sh ../up a/b", []string{"/tmp/My Files/a b.txt", "/var/log/syslog", "/usr/bin", "/bin", "~/notes", "./run.sh", "../up"}},
		{"quoted", `name "Kria board" id 'abc 1' empty ""`, []string{"Kria board", "abc 1"}},
		{"text", "  Connect to the VPN  \n\nsecond line", []string{"Connect to the VPN", "second line"}},
		{"path", "no paths here", []string{"no", "paths", "here"}},
		{"/v[0-9]+/", "release v12 and v3", []string{"v12", "v3"}},
	}
	for _, c := range cases {
		if got := pickable(c.output, c.expect); !reflect.DeepEqual(got, c.want) {
			t.Errorf("expect=%s in %q:\n got %q\nwant %q", c.expect, c.output, got, c.want)
		}
	}
}

func TestPresetsCheckTypedAnswers(t *testing.T) {
	cases := []struct {
		expect, answer string
		ok             bool
	}{
		{"word", "eth0", true},
		{"word", "two words", false},
		{"number", "-2.5", true},
		{"number", "1e3", false},
		{"ipv4", "10.42.0.17", true},
		{"ipv4", "10.42.0.256", false},
		{"mac", "2C:CF:67:0A:11:3B", true},
		{"mac", "2c:cf:67", false},
		{"url", "https://example.com", true},
		{"url", "example.com", false},
		{"path", "/tmp/My Files", true},
		{"path", "~", true},
		{"path", "notes", false},
		{"quoted", "anything at all", true},
		{"text", "Connect to the VPN", true},
		{"text", "two\nlines", false},
		{"/v[0-9]+/", "v12", true},
		{"/v[0-9]+/", "v12x", false},
	}
	for _, c := range cases {
		if err := validateAnswer(c.expect, c.answer); (err == nil) != c.ok {
			t.Errorf("expect=%s answer %q: got %v", c.expect, c.answer, err)
		}
	}
	if _, err := expectPreset("colour"); err == nil || !strings.Contains(err.Error(), "ipv4, mac, number, path, quoted, text, url, word") {
		t.Errorf("unknown preset: got %v", err)
	}
}
