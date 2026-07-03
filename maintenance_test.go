package emitter

import (
	"os"
	"strings"
	"testing"
)

func TestMaintenanceTasksExposeRequiredGates(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}

	text := string(data)
	for _, task := range []string{"deps:update", "deps:submodules", "lint", "test"} {
		if !strings.Contains(text, "\n  "+task+":\n") {
			t.Fatalf("Taskfile.yml missing %q task", task)
		}
	}
}

func TestReadmeGoVersionMatchesModule(t *testing.T) {
	t.Parallel()

	mod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}

	goVersion := ""
	for _, line := range strings.Split(string(mod), "\n") {
		if version, ok := strings.CutPrefix(line, "go "); ok {
			goVersion = strings.TrimSpace(version)
			break
		}
	}
	if goVersion == "" {
		t.Fatal("go.mod missing go directive")
	}

	want := "Requires Go " + goVersion + " or newer."
	if !strings.Contains(string(readme), want) {
		t.Fatalf("README.md missing %q", want)
	}
}

func TestAgentsIsClaudeSymlink(t *testing.T) {
	t.Parallel()

	info, err := os.Lstat("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("AGENTS.md must be a symlink to CLAUDE.md")
	}

	target, err := os.Readlink("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if target != "CLAUDE.md" {
		t.Fatalf("AGENTS.md symlink target = %q, want CLAUDE.md", target)
	}
}

func TestTaskfileModulesIncludeRootAndPool(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("Taskfile.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "MODULES:") {
		t.Fatal("Taskfile.yml missing MODULES definition")
	}
	if !strings.Contains(text, "printf '. ./pool\\n'") {
		t.Fatal("Taskfile.yml MODULES must include root and ./pool")
	}
}
