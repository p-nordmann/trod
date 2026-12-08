package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// harmlessCommands are the real commands the example tests may run: the
// shells, what trod's shell setup uses, and tools that only read or print.
var harmlessCommands = []string{"sh", "bash", "zsh", "fish", "env", "mktemp", "rm", "cat", "sort", "tail", "head", "date", "mkdir", "sync", "sleep", "sed", "grep", "tr", "ls", "touch", "dirname"}

// newExampleEnv runs the example recipes against made-up disks, pods and
// devices: the commands in testdata/example-fakes. Every other command is
// missing, so nothing real can be changed.
func newExampleEnv(t *testing.T) *testEnv {
	e := newEnv(t)
	examples, _ := filepath.Abs("examples")
	fakes, _ := filepath.Abs("testdata/example-fakes")
	harmless := filepath.Join(e.root, "harmless")
	os.MkdirAll(harmless, 0o700)
	for _, name := range harmlessCommands {
		if path, err := exec.LookPath(name); err == nil {
			os.Symlink(path, filepath.Join(harmless, name))
		}
	}
	e.setVar("PATH", fakes+":"+harmless+":"+binDir)
	e.setVar("TROD_PATH", examples)
	return e
}

func TestExamplesReachNoRealCommand(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newExampleEnv(t)
			s := e.open(shell)
			s.run("cp /etc/hostname copied; sudo cp /etc/hostname copied; echo do''ne", "\ndone")
			s.waitFor("sudo (fake): there is no made-up cp")
			if _, err := os.Stat(filepath.Join(e.root, "work", "copied")); err == nil {
				t.Fatalf("a real cp ran:\n%s", s.screen())
			}
		})
	}
}

func TestWriteADiskImage(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newExampleEnv(t)
			s := e.open(shell)
			s.startRecipe("disk image", "Write a disk image to an SD card or USB key")
			s.waitFor("NEXT STEP", "find ~/Downloads")
			s.keys("Enter")
			s.waitFor("? Which image do we write?", "Answer  "+filepath.Join(e.root, "home", "Downloads", "kria-ubuntu-22.04-k26-server.img"))
			s.keys("Enter")
			s.waitFor("NEXT STEP", "lsblk -d")
			s.keys("Enter")
			s.waitFor("? Which disk is the SD card or USB key?", "Answer  nvme0n1")
			s.keys("Enter")
			s.waitFor("/dev/nvme0n1 is not removable: it is 476.9G Samsung SSD 980 PRO 500GB", "^B  previous step")
			s.keys("C-b")
			s.waitFor("? Which disk is the SD card or USB key?", "sdb      29.7G usb     1 SanDisk Ultra Fit")
			s.text("sdb")
			s.keys("Enter")
			s.waitFor("About to erase /dev/sdb: 29.7G SanDisk Ultra Fit.", "Would run: sudo umount /dev/$partition", "partition=sdb1")
			s.keys("Enter")
			s.waitFor("partition=sdb2")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "Would run: sudo dd if=$image of=/dev/$disk")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "$ sync")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			written := "Would run: sudo dd if=" + filepath.Join(e.root, "home", "Downloads", "kria-ubuntu-22.04-k26-server.img") + " of=/dev/sdb bs=4M"
			s.waitUntil([]string{written}, func(screen, text string) bool {
				return strings.Contains(strings.ReplaceAll(screen, "\n", ""), text)
			})
		})
	}
}

func TestFreeSpaceOnAFullDisk(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newExampleEnv(t)
			s := e.open(shell)
			s.startRecipe("almost full", "Free space on a disk that is almost full")
			for _, step := range []struct{ command, question, answer string }{
				{"$ df -h", "? Which mount point is almost full?", "/var"},
				{`sudo du -xh --max-depth=1 "$mount"`, "? Which folder inside it takes the most space?", "/var/log"},
				{`sudo du -xh --max-depth=1 "$folder"`, "? Which folder inside it takes the most space?", "/var/log/app"},
				{`sudo find "$culprit"`, "? Which file can go?", "/var/log/app/app.log.1"},
			} {
				s.waitFor("NEXT STEP", step.command)
				s.keys("Enter")
				s.waitFor(step.question)
				s.text(step.answer)
				s.keys("Enter")
			}
			s.waitFor("NEXT STEP", "Would run: sudo rm -i $file")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `df -h "$mount"`)
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitFor("Would run: sudo rm -i /var/log/app/app.log.1", "97% /var")
		})
	}
}

func TestDealWithACrashingPod(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newExampleEnv(t)
			s := e.open(shell)
			s.startRecipe("crash-looping", "Deal with a crash-looping pod")
			s.waitFor("? Paste the alert.")
			s.text("[FIRING] KubePodCrashLooping payments/payments-api cluster=prod-eu-1")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "kubectl config get-contexts")
			s.keys("Enter")
			s.waitFor("? Which cluster is this alert about? [FIRING]")
			s.text("prod-eu-1")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "get pods --all-namespaces")
			s.keys("Enter")
			s.waitFor("? Which pod is crash-looping?")
			s.text("payments-api-6c8d7f9b5-r2kxq")
			s.keys("Enter")
			for _, command := range []string{`-n "$namespace" logs`, `-n "$namespace" describe pod`, "-n $namespace delete pod", `-n "$namespace" get pods`} {
				s.waitFor("NEXT STEP", command)
				s.keys("Enter")
			}
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitFor("Would run: kubectl --context prod-eu-1 -n payments delete pod payments-api-6c8d7f9b5-r2kxq")
		})
	}
}

func TestCommissionADevice(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newExampleEnv(t)
			s := e.open(shell)
			s.startRecipe("commission", "Commission a device on site")
			for _, answer := range []struct{ question, text string }{
				{"? Which site is this?", "Lyon warehouse"},
				{"? What are you setting up?", "inverter"},
			} {
				s.waitFor(answer.question)
				s.text(answer.text)
				s.keys("Enter")
			}
			s.waitFor("NEXT STEP", "ip -br link")
			s.keys("Enter")
			s.waitFor("? Which Ethernet port is the device plugged into?")
			s.text("enx00e04c68a1b2")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "Would run: sudo ip addr add")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "sudo arp-scan")
			s.keys("Enter")
			s.waitFor("? Which address is the inverter?", "Helios Power Electronics GmbH")
			s.text("192.168.1.64")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `ping -c 3 "$address"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", `>> "$folder/$site.tsv"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", `ssh "admin@$address"`)
			s.keys("Enter")
			s.waitFor("hx8>")
			s.text("status")
			s.keys("Enter")
			s.waitFor("state: waiting for commissioning")
			s.text("exit")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "Would run: sudo ip addr del")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			report := readFile(t, filepath.Join(e.root, "home", "site-reports", "Lyon warehouse.tsv"))
			if !strings.Contains(report, "\tinverter\t192.168.1.64\t4c:bd:8f:12:34:56\n") {
				t.Fatalf("unexpected site report: %q", report)
			}
		})
	}
}
