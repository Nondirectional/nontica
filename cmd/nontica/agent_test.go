package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func newUpdateFlagSetForTest(t *testing.T, args ...string) (*pflag.FlagSet, agentUpdateFlags) {
	t.Helper()
	var flags agentUpdateFlags
	fs := pflag.NewFlagSet("update", pflag.ContinueOnError)
	fs.StringVar(&flags.name, "name", "", "")
	fs.StringVar(&flags.model, "model", "", "")
	fs.StringVar(&flags.thinking, "thinking", "", "")
	fs.StringVar(&flags.runtimeID, "runtime", "", "")
	fs.Int32Var(&flags.maxConcurrent, "max-concurrent", 0, "")
	fs.StringVar(&flags.instruction, "instruction", "", "")
	fs.StringVar(&flags.instructionFile, "instruction-file", "", "")
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	return fs, flags
}

func TestBuildAgentUpdateBodyOnlyChangedFlags(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--model", "gpt-x", "--thinking", "high")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	want := map[string]any{"model": "gpt-x", "thinking_level": "high"}
	if len(body) != len(want) {
		t.Fatalf("body = %v, want %v", body, want)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("body[%s] = %v, want %v", k, body[k], v)
		}
	}
}

func TestBuildAgentUpdateBodyExplicitEmptyInstruction(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--instruction", "")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if len(body) != 1 || body["instruction"] != "" {
		t.Fatalf("body = %v, want {instruction: \"\"}", body)
	}
}

func TestBuildAgentUpdateBodyInstructionFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "instr.md")
	content := "Always answer in Chinese.\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, flags := newUpdateFlagSetForTest(t, "--instruction-file", path)
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["instruction"] != content {
		t.Fatalf("body[instruction] = %q, want %q", body["instruction"], content)
	}
}

func TestBuildAgentUpdateBodyMaxConcurrent(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--max-concurrent", "3")
	body, err := buildAgentUpdateBody(fs, flags)
	if err != nil {
		t.Fatalf("buildAgentUpdateBody: %v", err)
	}
	if body["max_concurrent_tasks"] != int32(3) {
		t.Fatalf("body = %v, want max_concurrent_tasks=3", body)
	}
}

func TestBuildAgentUpdateBodyMutuallyExclusiveInstructionFlags(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t, "--instruction", "a", "--instruction-file", "/tmp/x.md")
	if _, err := buildAgentUpdateBody(fs, flags); err == nil || !strings.Contains(err.Error(), "不能同时使用") {
		t.Fatalf("err = %v, want mutual-exclusion error", err)
	}
}

func TestBuildAgentUpdateBodyNoFieldsChanged(t *testing.T) {
	fs, flags := newUpdateFlagSetForTest(t)
	if _, err := buildAgentUpdateBody(fs, flags); !errors.Is(err, errNoAgentUpdateFields) {
		t.Fatalf("err = %v, want errNoAgentUpdateFields", err)
	}
}

func TestResolveAgentInstructionFileReadFailure(t *testing.T) {
	if _, err := resolveAgentInstruction("", filepath.Join(t.TempDir(), "missing.md")); err == nil {
		t.Fatal("expected read failure error")
	}
}

func TestInstructionMark(t *testing.T) {
	yes := "yes"
	empty := ""
	if got := instructionMark(&yes); got != "yes" {
		t.Fatalf("instructionMark(yes) = %q", got)
	}
	if got := instructionMark(&empty); got != "-" {
		t.Fatalf("instructionMark(empty) = %q", got)
	}
	if got := instructionMark(nil); got != "-" {
		t.Fatalf("instructionMark(nil) = %q", got)
	}
}
