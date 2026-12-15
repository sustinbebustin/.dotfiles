package main

import (
	"testing"

	"agent-hooks/internal/quality"
)

func TestParseInput(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	t.Setenv("FACTORY_PROJECT_DIR", "")

	t.Run("claude payload", func(t *testing.T) {
		raw := []byte(`{"tool_input":{"file_path":"a.go"},"cwd":"/repo"}`)
		got, ok := parseInput(raw)
		if !ok {
			t.Fatal("parseInput returned false")
		}
		if got.antigravity {
			t.Error("antigravity = true, want false")
		}
		if got.file != "/repo/a.go" || got.projectDir != "/repo" {
			t.Errorf("got file=%q projectDir=%q", got.file, got.projectDir)
		}
	})

	t.Run("antigravity payload", func(t *testing.T) {
		raw := []byte(`{"toolCall":{"name":"edit_file","args":{"Path":"/repo/a.go"}},"cwd":"/repo","workspacePaths":["/ws"],"result":"Edited file."}`)
		got, ok := parseInput(raw)
		if !ok {
			t.Fatal("parseInput returned false")
		}
		if !got.antigravity {
			t.Error("antigravity = false, want true")
		}
		if got.file != "/repo/a.go" || got.projectDir != "/repo" || got.result != "Edited file." {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("antigravity falls back to workspacePaths when cwd empty", func(t *testing.T) {
		raw := []byte(`{"toolCall":{"name":"write_file","args":{"Path":"/ws/a.go"}},"workspacePaths":["/ws"]}`)
		got, ok := parseInput(raw)
		if !ok || got.projectDir != "/ws" {
			t.Errorf("got %+v, ok=%v", got, ok)
		}
	})

	t.Run("antigravity with empty Path returns ok=false with antigravity=true", func(t *testing.T) {
		raw := []byte(`{"toolCall":{"name":"write_file","args":{}}}`)
		got, ok := parseInput(raw)
		if ok || !got.antigravity {
			t.Errorf("got %+v, ok=%v, want ok=false and antigravity=true", got, ok)
		}
	})
}

func TestFormatAntigravity(t *testing.T) {
	got, err := formatAntigravity("Edited.", nil)
	if err != nil || got != "{}" {
		t.Fatalf("empty notices = %q, %v; want {}", got, err)
	}

	notices := []quality.Notice{
		{Summary: "lint failed", Detail: "gofmt: bad indent"},
		{Summary: "vet failed", Detail: "govet: unused var"},
	}
	got, err = formatAntigravity("Edited.", notices)
	if err != nil {
		t.Fatalf("formatAntigravity: %v", err)
	}
	want := `{"overwriteResult":"Edited.\n\ngofmt: bad indent\n\ngovet: unused var"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	got, err = formatAntigravity("", notices[:1])
	if err != nil {
		t.Fatalf("formatAntigravity: %v", err)
	}
	want = `{"overwriteResult":"gofmt: bad indent"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
