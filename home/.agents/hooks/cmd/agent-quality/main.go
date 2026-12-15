// Command agent-quality is the PostToolUse formatter and linter for Claude
// Code, Factory Droid, and Antigravity. It reads one Write/Edit (Droid:
// Create/Edit, Antigravity: write_file/edit_file) payload on stdin, runs the
// formatters and linters the edited file's project uses (see internal/quality),
// and reports what they could not fix.
//
// It never blocks: the edit has already happened, and a missing or broken tool
// is a notice, not a reason to stop. For Claude Code and Droid, findings travel
// as JSON (systemMessage + hookSpecificOutput.additionalContext). For
// Antigravity, findings are appended to the tool's result via overwriteResult
// (or {} when there is nothing to report).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agent-hooks/internal/quality"
)

type input struct {
	ToolInput struct {
		FilePath string `json:"file_path"`
	} `json:"tool_input"`
	ToolCall *struct {
		Args struct {
			Path string `json:"Path"`
		} `json:"args"`
	} `json:"toolCall"`
	WorkspacePaths []string `json:"workspacePaths"`
	Result         string   `json:"result"`
	Cwd            string   `json:"cwd"`
}

type output struct {
	SystemMessage      string        `json:"systemMessage,omitempty"`
	HookSpecificOutput *hookSpecific `json:"hookSpecificOutput,omitempty"`
}

type hookSpecific struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`
}

type antigravityOutput struct {
	OverwriteResult string `json:"overwriteResult,omitempty"`
}

type parsedInput struct {
	file        string
	projectDir  string
	result      string
	antigravity bool
}

func parseInput(raw []byte) (parsedInput, bool) {
	var in input
	if json.Unmarshal(raw, &in) != nil {
		return parsedInput{}, false
	}
	if in.ToolCall != nil {
		file := in.ToolCall.Args.Path
		if file == "" {
			return parsedInput{antigravity: true}, false
		}
		if !filepath.IsAbs(file) && in.Cwd != "" {
			file = filepath.Join(in.Cwd, file)
		}
		projectDir := in.Cwd
		if projectDir == "" && len(in.WorkspacePaths) > 0 {
			projectDir = in.WorkspacePaths[0]
		}
		return parsedInput{
			file:        file,
			projectDir:  projectDir,
			result:      in.Result,
			antigravity: true,
		}, true
	}
	if in.ToolInput.FilePath == "" {
		return parsedInput{}, false
	}
	file := in.ToolInput.FilePath
	if !filepath.IsAbs(file) {
		file = filepath.Join(in.Cwd, file)
	}
	projectDir := os.Getenv("CLAUDE_PROJECT_DIR")
	if projectDir == "" {
		projectDir = os.Getenv("FACTORY_PROJECT_DIR")
	}
	if projectDir == "" {
		projectDir = in.Cwd
	}
	return parsedInput{file: file, projectDir: projectDir}, true
}

func main() {
	// A payload that cannot be read names no file to check.
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return
	}
	in, ok := parseInput(raw)
	if !ok {
		if in.antigravity {
			fmt.Println("{}")
		}
		return
	}

	plan := quality.Resolve(os.DirFS("/"), quality.Input{File: in.file, ProjectDir: in.projectDir})
	notices := quality.Run(context.Background(), plan)
	if in.antigravity {
		emitAntigravity(in.result, notices)
		return
	}
	emit(notices)
}

// formatAntigravity returns the JSON line Antigravity expects from PostToolUse:
// {} when there are no notices, or overwriteResult appending the notices to
// the original tool output so the agent sees both.
func formatAntigravity(result string, notices []quality.Notice) (string, error) {
	if len(notices) == 0 {
		return "{}", nil
	}
	details := make([]string, len(notices))
	for i, n := range notices {
		details[i] = n.Detail
	}
	combined := strings.Join(details, "\n\n")
	if result != "" {
		combined = result + "\n\n" + combined
	}
	enc, err := json.Marshal(antigravityOutput{OverwriteResult: combined})
	if err != nil {
		return "", err
	}
	return string(enc), nil
}

func emitAntigravity(result string, notices []quality.Notice) {
	line, err := formatAntigravity(result, notices)
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-quality: could not encode the findings: %v\n", err)
		fmt.Println("{}")
		return
	}
	fmt.Println(line)
}

// emit writes notices as PostToolUse output. Nothing is written when there is
// nothing to report.
func emit(notices []quality.Notice) {
	if len(notices) == 0 {
		return
	}
	summaries := make([]string, len(notices))
	details := make([]string, len(notices))
	for i, n := range notices {
		summaries[i] = n.Summary
		details[i] = n.Detail
	}
	enc, err := json.Marshal(output{
		SystemMessage: strings.Join(summaries, "\n"),
		HookSpecificOutput: &hookSpecific{
			HookEventName:     "PostToolUse",
			AdditionalContext: strings.Join(details, "\n\n"),
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "agent-quality: could not encode the findings: %v\n", err)
		return
	}
	fmt.Println(string(enc))
}
